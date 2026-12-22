package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/shiftz300/cabbage-backend/internal/mcd"
	"github.com/shiftz300/cabbage-backend/internal/replay"
	"github.com/shiftz300/cabbage-backend/internal/store"
	"github.com/shiftz300/cabbage-backend/web"
)

type api struct {
	store  *store.Store
	player *replay.Player
}

func New(s *store.Store, p *replay.Player, adapter *mcd.Adapter, recorder *mcd.RecordingManager) http.Handler {
	a := &api{store: s, player: p}
	mux := http.NewServeMux()
	files := http.StripPrefix("/web", http.FileServerFS(web.Assets))
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		page, _ := web.Assets.ReadFile("index.html")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(page)
	})
	mux.Handle("GET /web/demo.css", files)
	mux.Handle("GET /web/demo.js", files)
	mux.HandleFunc("GET /api/v1/health", a.health)
	mux.HandleFunc("GET /api/v1/mcd", func(w http.ResponseWriter, r *http.Request) {
		respond(w, 200, adapter.State())
	})
	mux.HandleFunc("POST /api/v1/mcd/target", func(w http.ResponseWriter, r *http.Request) {
		if adapter == nil {
			problem(w, 409, "MCD adapter disabled")
			return
		}
		var req struct {
			Target string `json:"target"`
		}
		if err := store.DecodeJSON(http.MaxBytesReader(w, r.Body, 4096), &req); err != nil {
			problem(w, 400, "expected target IPv4 address and UDP port")
			return
		}
		target, label, err := mcd.ResolveTarget(req.Target)
		if err != nil {
			problem(w, 400, err.Error())
			return
		}
		if !recorder.BeginTargetChange() {
			problem(w, 409, "stop recording before changing target")
			return
		}
		defer recorder.EndTargetChange()
		state, err := adapter.SetTarget(r.Context(), target, label)
		if err != nil {
			problem(w, 503, err.Error())
			return
		}
		respond(w, 200, state)
	})
	mux.HandleFunc("PUT /api/v1/mcd/motors/{id}", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Enabled *bool `json:"enabled"`
		}
		if err := store.DecodeJSON(http.MaxBytesReader(w, r.Body, 4096), &req); err != nil || req.Enabled == nil {
			problem(w, 400, "expected enabled boolean")
			return
		}
		state, err := adapter.SetMotor(r.Context(), r.PathValue("id"), *req.Enabled)
		switch {
		case errors.Is(err, mcd.ErrMotorUnavailable), errors.Is(err, mcd.ErrMotorDisconnected):
			problem(w, 409, err.Error())
		case err != nil:
			problem(w, 503, err.Error())
		default:
			respond(w, 200, state)
		}
	})
	mux.HandleFunc("GET /api/v1/mcd/signals", func(w http.ResponseWriter, r *http.Request) {
		respond(w, 200, map[string]any{"items": adapter.Signals()})
	})
	if recorder != nil {
		registerMCDRecordingRoutes(mux, recorder, adapter)
	}
	mux.HandleFunc("GET /api/v1/signals", func(w http.ResponseWriter, r *http.Request) {
		items, err := a.store.Signals(r.Context())
		if err != nil {
			storageError(w, err)
			return
		}
		respond(w, 200, map[string]any{"items": items})
	})
	mux.HandleFunc("GET /api/v1/parameters", func(w http.ResponseWriter, r *http.Request) {
		items, err := a.store.Parameters(r.Context(), r.URL.Query().Get("component"))
		if err != nil {
			storageError(w, err)
			return
		}
		respond(w, 200, map[string]any{"items": items})
	})
	mux.HandleFunc("GET /api/v1/runs", func(w http.ResponseWriter, r *http.Request) {
		items, err := a.store.Runs(r.Context())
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
		respond(w, 200, a.player.State())
	})
	mux.HandleFunc("POST /api/v1/replay", a.start)
	mux.HandleFunc("DELETE /api/v1/replay", func(w http.ResponseWriter, r *http.Request) {
		respond(w, 200, a.player.Stop())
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

func (a *api) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	ok, err := a.store.Healthy(ctx)
	if err != nil || !ok {
		storageError(w, err)
		return
	}
	respond(w, 200, map[string]string{"status": "ok", "storage": "ok"})
}

func (a *api) loadEvents(w http.ResponseWriter, r *http.Request, id string) []store.Event {
	if !store.ValidID(id) {
		problem(w, 400, "invalid run")
		return nil
	}
	events, err := a.store.Events(r.Context(), id)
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

func (a *api) start(w http.ResponseWriter, r *http.Request) {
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
	err := store.DecodeJSON(http.MaxBytesReader(w, r.Body, 4096), &req)
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		problem(w, 413, "request too large")
		return
	}
	if err != nil || req.Speed <= 0 || !store.ValidID(req.Run) {
		problem(w, 400, "expected run and positive speed")
		return
	}
	if a.player.State().Status == "playing" {
		problem(w, 409, replay.ErrBusy.Error())
		return
	}
	events := a.loadEvents(w, r, req.Run)
	if events == nil {
		return
	}
	state, err := a.player.Start(events, req.Speed)
	if errors.Is(err, replay.ErrBusy) {
		problem(w, 409, err.Error())
		return
	}
	if err != nil {
		problem(w, 400, err.Error())
		return
	}
	respond(w, 200, state)
}

func (a *api) live(w http.ResponseWriter, r *http.Request) {
	updates, unsubscribe := a.player.Subscribe()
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
