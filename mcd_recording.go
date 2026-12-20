package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"time"
)

const recordingSchema = `
CREATE TABLE IF NOT EXISTS mcd_recordings (
    id TEXT PRIMARY KEY, started_at TEXT NOT NULL, source TEXT NOT NULL,
    layout TEXT NOT NULL, status TEXT NOT NULL, frame_count INTEGER NOT NULL DEFAULT 0,
    duration_ms INTEGER NOT NULL DEFAULT 0, error TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS mcd_recording_frames (
    recording_id TEXT NOT NULL, seq INTEGER NOT NULL, t_ms INTEGER NOT NULL,
    payload BLOB NOT NULL, PRIMARY KEY(recording_id, seq)
);
`

type mcdRecordingInfo struct {
	ID         string `json:"id"`
	StartedAt  string `json:"started_at"`
	Source     string `json:"source"`
	Status     string `json:"status"`
	FrameCount int64  `json:"frame_count"`
	DurationMS int64  `json:"duration_ms"`
	Error      string `json:"error,omitempty"`
}

type recordedMCDLayout struct {
	Bytes       int                   `json:"bytes"`
	ByteOrder   string                `json:"byte_order"`
	Definitions []mcdSignalDefinition `json:"definitions"`
}

func (m recordedMCDLayout) layout() (mcdLayout, binary.ByteOrder, error) {
	l := mcdLayout{Bytes: m.Bytes, scales: make(map[string]float64), definitions: m.Definitions}
	for _, d := range m.Definitions {
		l.Fields = append(l.Fields, mcdField{Signal: d.Signal, Type: d.Type, Offset: d.Offset, Bit: d.Bit})
		l.scales[d.Signal] = d.Scale
	}
	if err := l.validate(); err != nil {
		return l, nil, err
	}
	switch m.ByteOrder {
	case "big":
		return l, binary.BigEndian, nil
	case "little":
		return l, binary.LittleEndian, nil
	default:
		return l, nil, errors.New("invalid recorded byte order")
	}
}

type recordedFrame struct {
	seq, tMS int64
	data     []byte
}

type mcdRecordingSession struct {
	info      mcdRecordingInfo
	started   time.Time
	queue     chan recordedFrame
	done      chan struct{}
	accepting bool
}

type mcdReplayProgress struct {
	ReplayID   string `json:"replay_id"`
	ID         string `json:"id"`
	Status     string `json:"status"`
	PositionMS int64  `json:"position_ms"`
	DurationMS int64  `json:"duration_ms"`
	Frame      int64  `json:"frame"`
	FrameCount int64  `json:"frame_count"`
	Error      string `json:"error,omitempty"`
}

type mcdReplayFrame struct {
	mcdReplayProgress
	Feedback map[string]any `json:"feedback"`
	RXHex    string         `json:"rx_hex,omitempty"`
}

type mcdPlaybackSession struct {
	state  mcdReplayFrame
	cancel context.CancelFunc
	done   chan struct{}
}

type mcdRecordingManager struct {
	db             *sql.DB
	player         *Player
	mu             sync.Mutex
	active         *mcdRecordingSession
	playback       *mcdPlaybackSession
	targetChanging bool
}

var (
	errMCDRecordingBusy = errors.New("MCD recording already active")
	errMCDNothing       = errors.New("no active MCD recording")
	errMCDNoFrames      = errors.New("MCD recording has no saved frames")
	errMCDReplayBusy    = errors.New("MCD replay already active")
)

func newMCDRecordingManager(db *sql.DB, player *Player) (*mcdRecordingManager, error) {
	if _, err := db.Exec(recordingSchema); err != nil {
		return nil, err
	}
	if _, err := db.Exec("UPDATE mcd_recordings SET status='interrupted' WHERE status='recording'"); err != nil {
		return nil, err
	}
	return &mcdRecordingManager{db: db, player: player}, nil
}

// Keep each recording associated with the source endpoint it started with.
func (r *mcdRecordingManager) beginTargetChange() bool {
	if r == nil {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active != nil || r.targetChanging {
		return false
	}
	r.targetChanging = true
	return true
}

func (r *mcdRecordingManager) endTargetChange() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.targetChanging = false
	r.mu.Unlock()
}

func (r *mcdRecordingManager) start(ctx context.Context, adapter *mcdAdapter) (mcdRecordingInfo, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active != nil || r.targetChanging {
		return mcdRecordingInfo{}, errMCDRecordingBusy
	}
	now := time.Now()
	source := adapter.state().RXPeer
	if source == "" {
		source = adapter.state().Remote
	}
	info := mcdRecordingInfo{
		ID:        "mcd-" + now.UTC().Format("20060102T150405.000000000Z"),
		StartedAt: now.UTC().Format(time.RFC3339Nano), Source: source, Status: "recording",
	}
	layout, err := json.Marshal(recordedMCDLayout{Bytes: adapter.config.RX.Bytes,
		ByteOrder: adapter.config.ByteOrder, Definitions: adapter.signals()})
	if err != nil {
		return info, err
	}
	if _, err := r.db.ExecContext(ctx, "INSERT INTO mcd_recordings(id,started_at,source,layout,status) VALUES(?,?,?,?,?)",
		info.ID, info.StartedAt, info.Source, string(layout), info.Status); err != nil {
		return info, err
	}
	s := &mcdRecordingSession{info: info, started: now, accepting: true, queue: make(chan recordedFrame, 4096), done: make(chan struct{})}
	r.active = s
	go r.writeRecording(s)
	return info, nil
}

// Capture every accepted datagram with its original arrival time, independently
// of the sampled WebSocket display. The receiver never waits for disk I/O.
func (r *mcdRecordingManager) capture(raw []byte, now time.Time) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.active
	if s == nil || !s.accepting {
		return
	}
	frame := recordedFrame{s.info.FrameCount + 1, max(0, now.Sub(s.started).Milliseconds()), bytes.Clone(raw)}
	select {
	case s.queue <- frame:
		s.info.FrameCount = frame.seq
		s.info.DurationMS = frame.tMS
	default:
		s.info.Error = "recording queue full"
		s.accepting = false
		close(s.queue)
	}
}

func (r *mcdRecordingManager) persistFrames(id string, frames []recordedFrame) error {
	if len(frames) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, "INSERT INTO mcd_recording_frames(recording_id,seq,t_ms,payload) VALUES(?,?,?,?)")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, f := range frames {
		if _, err := stmt.ExecContext(ctx, id, f.seq, f.tMS, f.data); err != nil {
			return err
		}
	}
	last := frames[len(frames)-1]
	if _, err := tx.ExecContext(ctx, "UPDATE mcd_recordings SET frame_count=?,duration_ms=? WHERE id=?", last.seq, last.tMS, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *mcdRecordingManager) writeRecording(s *mcdRecordingSession) {
	defer close(s.done)
	batch := make([]recordedFrame, 0, 128)
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	var failure error
	flush := func() {
		if failure == nil && len(batch) != 0 {
			failure = r.persistFrames(s.info.ID, batch)
			clear(batch)
			batch = batch[:0]
		}
	}
record:
	for failure == nil {
		select {
		case f, ok := <-s.queue:
			if !ok {
				flush()
				break record
			}
			batch = append(batch, f)
			if len(batch) == cap(batch) {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
	r.mu.Lock()
	if s.accepting {
		close(s.queue)
		s.accepting = false
	}
	if failure != nil {
		s.info.Error = failure.Error()
	}
	status := "completed"
	if s.info.Error != "" {
		status = "error"
	}
	message := s.info.Error
	r.mu.Unlock()
	// Only the committed frame count is retained, including on partial failure.
	_, finalErr := r.db.Exec("UPDATE mcd_recordings SET status=?,error=? WHERE id=?", status, message, s.info.ID)
	r.mu.Lock()
	if finalErr != nil {
		s.info.Error = finalErr.Error()
	}
	if r.active == s {
		r.active = nil
	}
	r.mu.Unlock()
}

func (r *mcdRecordingManager) stop(ctx context.Context) (mcdRecordingInfo, error) {
	r.mu.Lock()
	s := r.active
	if s == nil {
		r.mu.Unlock()
		return mcdRecordingInfo{}, errMCDNothing
	}
	if s.accepting {
		s.accepting = false
		close(s.queue)
	}
	r.mu.Unlock()
	select {
	case <-s.done:
		r.mu.Lock()
		finalError := s.info.Error
		r.mu.Unlock()
		var info mcdRecordingInfo
		err := r.db.QueryRowContext(ctx, "SELECT id,started_at,source,status,frame_count,duration_ms,error FROM mcd_recordings WHERE id=?", s.info.ID).
			Scan(&info.ID, &info.StartedAt, &info.Source, &info.Status, &info.FrameCount, &info.DurationMS, &info.Error)
		if err == nil && info.Status == "recording" && finalError != "" {
			err = errors.New(finalError)
		}
		return info, err
	case <-ctx.Done():
		return mcdRecordingInfo{}, ctx.Err()
	}
}

type mcdRecordingList struct {
	Items    []mcdRecordingInfo `json:"items"`
	Active   *mcdRecordingInfo  `json:"active"`
	Playback *mcdReplayProgress `json:"playback"`
	Current  *mcdReplayFrame    `json:"current,omitempty"`
}

func (r *mcdRecordingManager) list(ctx context.Context, includeCurrent bool) (mcdRecordingList, error) {
	list := mcdRecordingList{Items: []mcdRecordingInfo{}}
	rows, err := r.db.QueryContext(ctx, "SELECT id,started_at,source,status,frame_count,duration_ms,error FROM mcd_recordings ORDER BY started_at DESC")
	if err != nil {
		return list, err
	}
	for rows.Next() {
		var info mcdRecordingInfo
		if err := rows.Scan(&info.ID, &info.StartedAt, &info.Source, &info.Status, &info.FrameCount, &info.DurationMS, &info.Error); err != nil {
			rows.Close()
			return list, err
		}
		list.Items = append(list.Items, info)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return list, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active != nil {
		info := r.active.info
		list.Active = &info
	}
	if r.playback != nil {
		current := r.playback.state
		progress := current.mcdReplayProgress
		list.Playback = &progress
		// A reconnect can restore the latest sampled replay even if no new WS
		// frame arrives. Only include this image while a replay exists.
		if includeCurrent {
			list.Current = &current
		}
	}
	return list, nil
}

func (r *mcdRecordingManager) recording(ctx context.Context, id string) (mcdRecordingInfo, recordedMCDLayout, error) {
	var info mcdRecordingInfo
	var layout recordedMCDLayout
	var raw string
	err := r.db.QueryRowContext(ctx, "SELECT id,started_at,source,status,frame_count,duration_ms,error,layout FROM mcd_recordings WHERE id=?", id).
		Scan(&info.ID, &info.StartedAt, &info.Source, &info.Status, &info.FrameCount, &info.DurationMS, &info.Error, &raw)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &layout)
	}
	return info, layout, err
}

func (r *mcdRecordingManager) readFrames(ctx context.Context, id string, after int64) ([]recordedFrame, error) {
	rows, err := r.db.QueryContext(ctx, "SELECT seq,t_ms,payload FROM mcd_recording_frames WHERE recording_id=? AND seq>? ORDER BY seq LIMIT 128", id, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	batch := make([]recordedFrame, 0, 128)
	for rows.Next() {
		var f recordedFrame
		if err := rows.Scan(&f.seq, &f.tMS, &f.data); err != nil {
			return nil, err
		}
		batch = append(batch, f)
	}
	return batch, rows.Err()
}

func (r *mcdRecordingManager) publishPlayback(s *mcdPlaybackSession, state mcdReplayFrame) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.playback != s {
		return
	}
	s.state = state
	r.player.mu.Lock()
	r.player.publishLocked(Message{"mcd_replay", state})
	r.player.mu.Unlock()
}

func (r *mcdRecordingManager) startReplay(ctx context.Context, id string) (mcdReplayFrame, error) {
	info, saved, err := r.recording(ctx, id)
	if err != nil {
		return mcdReplayFrame{}, err
	}
	if info.Status == "recording" {
		return mcdReplayFrame{}, errMCDRecordingBusy
	}
	if info.FrameCount == 0 {
		return mcdReplayFrame{}, errMCDNoFrames
	}
	layout, order, err := saved.layout()
	if err != nil {
		return mcdReplayFrame{}, err
	}
	r.mu.Lock()
	if r.playback != nil && r.playback.state.Status == "playing" {
		r.mu.Unlock()
		return mcdReplayFrame{}, errMCDReplayBusy
	}
	playCtx, cancel := context.WithCancel(context.Background())
	state := mcdReplayFrame{
		mcdReplayProgress: mcdReplayProgress{ReplayID: time.Now().UTC().Format("20060102T150405.000000000Z"), ID: id, Status: "playing", DurationMS: info.DurationMS, FrameCount: info.FrameCount},
		Feedback:          layout.unknown(),
	}
	s := &mcdPlaybackSession{state: state, cancel: cancel, done: make(chan struct{})}
	r.playback = s
	r.mu.Unlock()
	r.publishPlayback(s, state)
	go r.playRecording(playCtx, s, state, layout, order)
	return state, nil
}

func (r *mcdRecordingManager) playRecording(ctx context.Context, s *mcdPlaybackSession, state mcdReplayFrame, layout mcdLayout, order binary.ByteOrder) {
	defer close(s.done)
	defer s.cancel()
	start := time.Now()
	var cursor int64
	lastPublished := int64(-200)
	finish := func(status string, err error) {
		state.Status = status
		if err != nil {
			state.Error = err.Error()
		}
		r.publishPlayback(s, state)
	}
	for cursor < state.FrameCount {
		if ctx.Err() != nil {
			finish("stopped", nil)
			return
		}
		batch, err := r.readFrames(ctx, state.ID, cursor)
		if err != nil {
			if ctx.Err() != nil {
				finish("stopped", nil)
			} else {
				finish("error", err)
			}
			return
		}
		if len(batch) == 0 {
			finish("error", errors.New("recorded frames missing"))
			return
		}
		for _, f := range batch {
			delay := time.Until(start.Add(time.Duration(f.tMS) * time.Millisecond))
			if delay > 0 {
				timer := time.NewTimer(delay)
				select {
				case <-ctx.Done():
					timer.Stop()
					finish("stopped", nil)
					return
				case <-timer.C:
				}
			}
			if ctx.Err() != nil {
				finish("stopped", nil)
				return
			}
			cursor = f.seq
			// Preserve arrival timing and all stored frames, while limiting
			// the display stream to a responsive five full snapshots/second.
			if f.seq != state.FrameCount && f.tMS-lastPublished < 200 {
				continue
			}
			values, err := layout.decode(f.data, order)
			if err != nil {
				finish("error", err)
				return
			}
			state.Frame, state.PositionMS, state.Feedback = f.seq, f.tMS, values
			state.RXHex = hex.EncodeToString(f.data)
			lastPublished = f.tMS
			if f.seq == state.FrameCount {
				finish("completed", nil)
				return
			}
			r.publishPlayback(s, state)
		}
	}
	finish("completed", nil)
}

func (r *mcdRecordingManager) stopReplay(ctx context.Context) error {
	r.mu.Lock()
	s := r.playback
	if s == nil || s.state.Status != "playing" {
		r.mu.Unlock()
		return nil
	}
	s.cancel()
	r.mu.Unlock()
	select {
	case <-s.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *mcdRecordingManager) close() {
	if r == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, _ = r.stop(ctx)
	_ = r.stopReplay(ctx)
}
