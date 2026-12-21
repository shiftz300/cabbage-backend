package httpapi

import (
	"database/sql"
	"errors"
	"net/http"

	"github.com/shiftz300/cabbage-backend/internal/mcd"
	"github.com/shiftz300/cabbage-backend/internal/store"
)

func recordingProblem(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, mcd.ErrRecordingBusy), errors.Is(err, mcd.ErrReplayBusy):
		problem(w, 409, err.Error())
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, mcd.ErrNothing):
		problem(w, 404, "recording not found")
	case errors.Is(err, mcd.ErrNoFrames):
		problem(w, 400, err.Error())
	default:
		storageError(w, err)
	}
}

func registerMCDRecordingRoutes(mux *http.ServeMux, r *mcd.RecordingManager, adapter *mcd.Adapter) {
	mux.HandleFunc("GET /api/v1/mcd/recordings", func(w http.ResponseWriter, req *http.Request) {
		list, err := r.List(req.Context(), req.URL.Query().Get("current") == "1")
		if err != nil {
			recordingProblem(w, err)
			return
		}
		respond(w, 200, list)
	})
	mux.HandleFunc("POST /api/v1/mcd/recordings", func(w http.ResponseWriter, req *http.Request) {
		if adapter == nil {
			problem(w, 409, "MCD adapter disabled")
			return
		}
		info, err := r.Start(req.Context(), adapter)
		if err != nil {
			recordingProblem(w, err)
			return
		}
		respond(w, 201, info)
	})
	mux.HandleFunc("DELETE /api/v1/mcd/recording", func(w http.ResponseWriter, req *http.Request) {
		info, err := r.Stop(req.Context())
		if err != nil {
			recordingProblem(w, err)
			return
		}
		respond(w, 200, info)
	})
	mux.HandleFunc("GET /api/v1/mcd/recordings/{id}/signals", func(w http.ResponseWriter, req *http.Request) {
		id := req.PathValue("id")
		if !store.ValidID(id) {
			problem(w, 400, "invalid recording id")
			return
		}
		definitions, err := r.RecordingSignals(req.Context(), id)
		if err != nil {
			recordingProblem(w, err)
			return
		}
		respond(w, 200, map[string]any{"items": definitions})
	})
	mux.HandleFunc("POST /api/v1/mcd/replay", func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			ID string `json:"id"`
		}
		if err := store.DecodeJSON(http.MaxBytesReader(w, req.Body, 4096), &body); err != nil || !store.ValidID(body.ID) {
			problem(w, 400, "expected recording id")
			return
		}
		state, err := r.StartReplay(req.Context(), body.ID)
		if err != nil {
			recordingProblem(w, err)
			return
		}
		respond(w, 200, state)
	})
	mux.HandleFunc("DELETE /api/v1/mcd/replay", func(w http.ResponseWriter, req *http.Request) {
		if err := r.StopReplay(req.Context()); err != nil {
			recordingProblem(w, err)
			return
		}
		respond(w, 200, map[string]string{"status": "stopped"})
	})
}
