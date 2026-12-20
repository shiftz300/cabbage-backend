package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

//go:embed web/index.html web/demo.css web/demo.js
var demoPage embed.FS

type API struct {
	store  *Store
	player *Player
}

func (a *API) routes() http.Handler {
	return a.routesWithMCD(nil)
}

func (a *API) routesWithMCD(adapter *mcdAdapter) http.Handler {
	return a.routesWithMCDRecorder(adapter, nil)
}

func (a *API) routesWithMCDRecorder(adapter *mcdAdapter, recorder *mcdRecordingManager) http.Handler {
	mux := http.NewServeMux()
	files := http.FileServerFS(demoPage)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		page, _ := demoPage.ReadFile("web/index.html")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(page)
	})
	mux.Handle("GET /web/demo.css", files)
	mux.Handle("GET /web/demo.js", files)
	mux.HandleFunc("GET /api/v1/health", a.health)
	mux.HandleFunc("GET /api/v1/mcd", func(w http.ResponseWriter, r *http.Request) {
		respond(w, 200, adapter.state())
	})
	mux.HandleFunc("POST /api/v1/mcd/target", func(w http.ResponseWriter, r *http.Request) {
		if adapter == nil {
			problem(w, 409, "MCD adapter disabled")
			return
		}
		var req struct {
			Target string `json:"target"`
		}
		if err := decodeJSON(http.MaxBytesReader(w, r.Body, 4096), &req); err != nil {
			problem(w, 400, "expected target IPv4 address and UDP port")
			return
		}
		target, label, err := resolveMCDTarget(req.Target)
		if err != nil {
			problem(w, 400, err.Error())
			return
		}
		if !recorder.beginTargetChange() {
			problem(w, 409, "stop recording before changing target")
			return
		}
		defer recorder.endTargetChange()
		state, err := adapter.setTarget(r.Context(), target, label)
		if err != nil {
			problem(w, 503, err.Error())
			return
		}
		respond(w, 200, state)
	})
	mux.HandleFunc("GET /api/v1/mcd/signals", func(w http.ResponseWriter, r *http.Request) {
		respond(w, 200, map[string]any{"items": adapter.signals()})
	})
	if recorder != nil {
		registerMCDRecordingRoutes(mux, recorder, adapter)
	}
	mux.HandleFunc("GET /api/v1/signals", func(w http.ResponseWriter, r *http.Request) {
		items, err := a.store.signals(r.Context())
		if err != nil {
			storageError(w, err)
			return
		}
		respond(w, 200, map[string]any{"items": items})
	})
	mux.HandleFunc("GET /api/v1/parameters", func(w http.ResponseWriter, r *http.Request) {
		items, err := a.store.parameters(r.Context(), r.URL.Query().Get("component"))
		if err != nil {
			storageError(w, err)
			return
		}
		respond(w, 200, map[string]any{"items": items})
	})
	mux.HandleFunc("GET /api/v1/runs", func(w http.ResponseWriter, r *http.Request) {
		items, err := a.store.runs(r.Context())
		if err != nil {
			storageError(w, err)
			return
		}
		respond(w, 200, map[string]any{"items": items})
	})
	mux.HandleFunc("GET /api/v1/runs/{id}/events", func(w http.ResponseWriter, r *http.Request) {
		if events := a.loadEvents(w, r, r.PathValue("id")); events != nil {
			respond(w, 200, map[string]any{"items": events})
		}
	})
	mux.HandleFunc("GET /api/v1/state", func(w http.ResponseWriter, r *http.Request) {
		respond(w, 200, a.player.state())
	})
	mux.HandleFunc("POST /api/v1/replay", a.start)
	mux.HandleFunc("DELETE /api/v1/replay", func(w http.ResponseWriter, r *http.Request) {
		respond(w, 200, a.player.stop())
	})
	mux.HandleFunc("GET /api/v1/live", a.live)
	return mux
}

func respond(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(data); err != nil {
		slog.Warn("write response", "error", err)
	}
}

func problem(w http.ResponseWriter, status int, message string) {
	respond(w, status, map[string]string{"error": message})
}

func storageError(w http.ResponseWriter, err error) {
	slog.Error("storage", "error", err)
	problem(w, 503, "storage unavailable")
}

func (a *API) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	var ok bool
	err := a.store.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events) AND EXISTS(SELECT 1 FROM parameters) AND EXISTS(SELECT 1 FROM signals)`).Scan(&ok)
	if err != nil || !ok {
		storageError(w, err)
		return
	}
	respond(w, 200, map[string]string{"status": "ok", "storage": "ok"})
}

func (a *API) loadEvents(w http.ResponseWriter, r *http.Request, id string) []Event {
	if !validID.MatchString(id) {
		problem(w, 400, "invalid run")
		return nil
	}
	events, err := a.store.events(r.Context(), id)
	if err != nil {
		storageError(w, err)
		return nil
	}
	if len(events) == 0 {
		problem(w, 404, "run not found")
		return nil
	}
	return events
}

func (a *API) start(w http.ResponseWriter, r *http.Request) {
	if ct := r.Header.Get("Content-Type"); ct != "" {
		if mt, _, _ := mime.ParseMediaType(ct); mt != "application/json" {
			problem(w, 415, "expected application/json")
			return
		}
	}
	var req struct {
		Run   string  `json:"run"`
		Speed float64 `json:"speed"`
	}
	err := decodeJSON(http.MaxBytesReader(w, r.Body, 4096), &req)
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		problem(w, 413, "request too large")
		return
	}
	if err != nil || req.Speed <= 0 || !validID.MatchString(req.Run) {
		problem(w, 400, "expected run and positive speed")
		return
	}
	if a.player.state().Status == "playing" {
		problem(w, 409, errBusy.Error())
		return
	}
	events := a.loadEvents(w, r, req.Run)
	if events == nil {
		return
	}
	state, err := a.player.start(events, req.Speed)
	if errors.Is(err, errBusy) {
		problem(w, 409, err.Error())
		return
	}
	if err != nil {
		problem(w, 400, err.Error())
		return
	}
	respond(w, 200, state)
}

func (a *API) live(w http.ResponseWriter, r *http.Request) {
	updates, unsubscribe := a.player.subscribe()
	defer unsubscribe()
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx := conn.CloseRead(r.Context())
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-updates:
			if !ok {
				conn.Close(websocket.StatusTryAgainLater, "subscriber too slow, reload history")
				return
			}
			writeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			err := wsjson.Write(writeCtx, conn, msg)
			cancel()
			if err != nil {
				return
			}
		}
	}
}
