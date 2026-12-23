package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/shiftz300/cabbage-backend/internal/httpapi"
	"github.com/shiftz300/cabbage-backend/internal/mcd"
	"github.com/shiftz300/cabbage-backend/internal/replay"
	"github.com/shiftz300/cabbage-backend/internal/store"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "HTTP listen address")
	path := flag.String("db", "cabbage.db", "SQLite file")
	events := flag.String("events", "", "additional v1 JSONL file to import at startup")
	mcdPath := flag.String("mcd", defaultMCDPath(), "NX MCD UDP adapter configuration (JSON, empty disables UDP)")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *addr, *path, *events, *mcdPath); err != nil {
		slog.Error("backend", "error", err)
		os.Exit(1)
	}
}

func defaultMCDPath() string {
	for _, name := range []string{"udp.local.json", "udp-nx12-control.json"} {
		path := filepath.Join("mcd", name)
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path
		}
	}
	return ""
}

func run(ctx context.Context, addr, path, events, mcdPath string) error {
	database, err := store.Open(ctx, path)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer database.Close()
	if events != "" {
		f, err := os.Open(events)
		if err != nil {
			return err
		}
		err = database.ImportJSONL(ctx, nil, f)
		f.Close()
		if err != nil {
			return fmt.Errorf("import %s: %w", events, err)
		}
	}

	dictionary, err := database.Signals(ctx)
	if err != nil {
		return err
	}
	player := replay.New(dictionary...)
	defer player.Stop()
	recorder, err := mcd.NewRecordingManager(database.DB(), player)
	if err != nil {
		return fmt.Errorf("open MCD recordings: %w", err)
	}
	defer recorder.Close()
	server := http.Server{
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	defer listener.Close()
	var adapter *mcd.Adapter
	if mcdPath != "" {
		config, err := mcd.LoadConfig(mcdPath)
		if err != nil {
			return fmt.Errorf("load MCD config: %w", err)
		}
		adapter, err = mcd.Start(ctx, config, player, recorder)
		if err != nil {
			return err
		}
		defer adapter.Close()
		slog.Info("MCD UDP", "local", adapter.State().Local, "remote", adapter.State().Remote)
	}
	server.Handler = httpapi.New(database, player, adapter, recorder)
	slog.Info("backend", "console", "http://"+listener.Addr().String()+"/", "db", path)
	outputCtx, cancelOutput := context.WithCancel(ctx)
	defer cancelOutput()
	messages, unsubscribe := player.Subscribe()
	defer unsubscribe()
	go func() {
		if err := replay.WriteStream(outputCtx, os.Stdout, messages); err != nil {
			unsubscribe()
			slog.Warn("stdout stream stopped", "error", err)
		}
	}()
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	select {
	case err := <-done:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return server.Shutdown(shutdown)
	}
}
