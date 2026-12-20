package main

import (
	"database/sql"
	"errors"
	"net/http"
)

func recordingProblem(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errMCDRecordingBusy), errors.Is(err, errMCDReplayBusy):
		problem(w, 409, err.Error())
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, errMCDNothing):
		problem(w, 404, "recording not found")
	case errors.Is(err, errMCDNoFrames):
		problem(w, 400, err.Error())
	default:
		storageError(w, err)
	}
}

func registerMCDRecordingRoutes(mux *http.ServeMux, r *mcdRecordingManager, adapter *mcdAdapter) {
	mux.HandleFunc("GET /api/v1/mcd/recordings", func(w http.ResponseWriter, req *http.Request) {
		list, err := r.list(req.Context(), req.URL.Query().Get("current") == "1")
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
		info, err := r.start(req.Context(), adapter)
		if err != nil {
			recordingProblem(w, err)
			return
		}
		respond(w, 201, info)
	})
	mux.HandleFunc("DELETE /api/v1/mcd/recording", func(w http.ResponseWriter, req *http.Request) {
		info, err := r.stop(req.Context())
		if err != nil {
			recordingProblem(w, err)
			return
		}
		respond(w, 200, info)
	})
	mux.HandleFunc("GET /api/v1/mcd/recordings/{id}/signals", func(w http.ResponseWriter, req *http.Request) {
		id := req.PathValue("id")
		if !validID.MatchString(id) {
			problem(w, 400, "invalid recording id")
			return
		}
		_, saved, err := r.recording(req.Context(), id)
		if err != nil {
			recordingProblem(w, err)
			return
		}
		respond(w, 200, map[string]any{"items": saved.Definitions})
	})
	mux.HandleFunc("POST /api/v1/mcd/replay", func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			ID string `json:"id"`
		}
		if err := decodeJSON(http.MaxBytesReader(w, req.Body, 4096), &body); err != nil || !validID.MatchString(body.ID) {
			problem(w, 400, "expected recording id")
			return
		}
		state, err := r.startReplay(req.Context(), body.ID)
		if err != nil {
			recordingProblem(w, err)
			return
		}
		respond(w, 200, state)
	})
	mux.HandleFunc("DELETE /api/v1/mcd/replay", func(w http.ResponseWriter, req *http.Request) {
		if err := r.stopReplay(req.Context()); err != nil {
			recordingProblem(w, err)
			return
		}
		respond(w, 200, map[string]string{"status": "stopped"})
	})
}
