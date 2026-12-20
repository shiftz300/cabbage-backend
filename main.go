package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "HTTP listen address")
	path := flag.String("db", "cabbage.db", "SQLite file")
	events := flag.String("events", "", "additional v1 JSONL file to import at startup")
	mcdPath := flag.String("mcd", "", "NX MCD UDP adapter configuration (JSON)")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *addr, *path, *events, *mcdPath); err != nil {
		slog.Error("backend", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, addr, path, events, mcdPath string) error {
	store, err := openStore(ctx, path)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer store.db.Close()
	if events != "" {
		f, err := os.Open(events)
		if err != nil {
			return err
		}
		err = store.importBatch(ctx, nil, JSONLSource{f})
		f.Close()
		if err != nil {
			return fmt.Errorf("import %s: %w", events, err)
		}
	}

	dictionary, err := store.signals(ctx)
	if err != nil {
		return err
	}
	api := &API{store, newPlayer(dictionary...)}
	defer api.player.stop()
	recorder, err := newMCDRecordingManager(store.db, api.player)
	if err != nil {
		return fmt.Errorf("open MCD recordings: %w", err)
	}
	defer recorder.close()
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
	var adapter *mcdAdapter
	if mcdPath != "" {
		config, err := loadMCDConfig(mcdPath)
		if err != nil {
			return fmt.Errorf("load MCD config: %w", err)
		}
		adapter, err = startMCDWithRecorder(ctx, config, api.player, recorder)
		if err != nil {
			return err
		}
		defer adapter.close()
		slog.Info("MCD UDP", "local", adapter.state().Local, "remote", adapter.state().Remote)
	}
	server.Handler = api.routesWithMCDRecorder(adapter, recorder)
	slog.Info("backend", "console", "http://"+listener.Addr().String()+"/", "db", path)
	outputCtx, cancelOutput := context.WithCancel(ctx)
	defer cancelOutput()
	messages, unsubscribe := api.player.subscribe()
	defer unsubscribe()
	go func() {
		if err := writeStream(outputCtx, os.Stdout, messages); err != nil {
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

// Keep stdout machine-readable and independent of the number of WS clients.
func writeStream(ctx context.Context, w io.Writer, messages <-chan Message) error {
	enc := json.NewEncoder(w)
	for {
		select {
		case <-ctx.Done():
			return nil
		case m, ok := <-messages:
			if !ok {
				return errors.New("output fell behind, check event history")
			}
			if err := enc.Encode(m); err != nil {
				return err
			}
		}
	}
}
