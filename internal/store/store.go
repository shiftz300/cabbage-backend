package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	_ "modernc.org/sqlite"

	"github.com/shiftz300/cabbage-backend/demo"
)

//go:embed schema.sql
var schema string

type Store struct{ db *sql.DB }

func (s *Store) DB() *sql.DB { return s.db }

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Healthy(ctx context.Context) (bool, error) {
	var ok bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events) AND EXISTS(SELECT 1 FROM parameters) AND EXISTS(SELECT 1 FROM signals)`).Scan(&ok)
	return ok, err
}

type Run struct {
	ID         string `json:"id"`
	EventCount int    `json:"event_count"`
	DurationMS int64  `json:"duration_ms"`
}

func Open(ctx context.Context, path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db}
	if err = s.init(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) init(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, "PRAGMA busy_timeout=5000; PRAGMA journal_mode=WAL;"); err != nil {
		return err
	}
	var version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version < 0 || version > 2 {
		return fmt.Errorf("unsupported schema version %d", version)
	}
	signals, err := parseSignals(demo.Signals)
	if err != nil {
		return err
	}
	params, err := parseParameters(demo.Parameters)
	if err != nil {
		return err
	}
	events, err := ReadJSONL(ctx, bytes.NewReader(bytes.Join([][]byte{demo.CutEvents, demo.MachineEvents}, []byte("\n"))))
	if err != nil {
		return err
	}

	// Upgrade the schema and seed all embedded data atomically, including on v1.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if version < 2 {
		if _, err = tx.ExecContext(ctx, schema); err != nil {
			return err
		}
	}
	if version > 0 {
		if err = retireDemo(ctx, tx); err != nil {
			return err
		}
	}
	for _, d := range signals {
		_, err = tx.ExecContext(ctx, `INSERT INTO signals(signal,device,label,unit,kind,availability,description)
            VALUES(?,?,?,?,?,?,?) ON CONFLICT(signal) DO UPDATE SET
            device=excluded.device,label=excluded.label,unit=excluded.unit,kind=excluded.kind,
            availability=excluded.availability,description=excluded.description`,
			d.Signal, d.Device, d.Label, d.Unit, d.Kind, d.Availability, d.Description)
		if err != nil {
			return err
		}
	}
	if err := insertBatch(ctx, tx, params, events); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Signals(ctx context.Context) ([]Signal, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT signal,device,label,unit,kind,availability,description FROM signals ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Signal{}
	for rows.Next() {
		var d Signal
		if err := rows.Scan(&d.Signal, &d.Device, &d.Label, &d.Unit, &d.Kind, &d.Availability, &d.Description); err != nil {
			return nil, err
		}
		items = append(items, d)
	}
	return items, rows.Err()
}

func (s *Store) ImportJSONL(ctx context.Context, params []Parameter, r io.Reader) error {
	events, err := ReadJSONL(ctx, r)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := insertBatch(ctx, tx, params, events); err != nil {
		return err
	}
	return tx.Commit()
}

func insertBatch(ctx context.Context, tx *sql.Tx, params []Parameter, events []Event) error {
	for _, p := range params {
		_, err := tx.ExecContext(ctx, `INSERT INTO parameters(component,parameter,value,unit,origin,source)
            VALUES(?,?,?,?,?,?) ON CONFLICT DO NOTHING`, p.Component, p.Parameter, p.Value, p.Unit, p.Origin, p.Source)
		if err != nil {
			return err
		}
	}
	for _, e := range events {
		if err := e.validate(); err != nil {
			return err
		}
		data, err := json.Marshal(e)
		if err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO events(run,source,device,seq,t_ms,payload)
            VALUES(?,?,?,?,?,?) ON CONFLICT(run,source,device,seq) DO NOTHING`,
			e.Run, e.Source, e.Device, e.Seq, e.TimeMS, string(data))
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			// A reused key with different contents would silently corrupt history.
			var old string
			err = tx.QueryRowContext(ctx, `SELECT payload FROM events WHERE run=? AND source=? AND device=? AND seq=?`,
				e.Run, e.Source, e.Device, e.Seq).Scan(&old)
			if err != nil {
				return err
			}
			if old != string(data) {
				return fmt.Errorf("conflicting event %s/%s/%s/%d", e.Run, e.Source, e.Device, e.Seq)
			}
		}
	}
	return nil
}

func (s *Store) Parameters(ctx context.Context, component string) ([]Parameter, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT component,parameter,value,unit,origin,source FROM parameters
        WHERE ?='' OR component=? ORDER BY rowid`, component, component)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Parameter{}
	for rows.Next() {
		var p Parameter
		if err := rows.Scan(&p.Component, &p.Parameter, &p.Value, &p.Unit, &p.Origin, &p.Source); err != nil {
			return nil, err
		}
		items = append(items, p)
	}
	return items, rows.Err()
}

func (s *Store) Runs(ctx context.Context) ([]Run, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT run,COUNT(*),MAX(t_ms) FROM events GROUP BY run ORDER BY run`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Run{}
	for rows.Next() {
		var run Run
		if err := rows.Scan(&run.ID, &run.EventCount, &run.DurationMS); err != nil {
			return nil, err
		}
		items = append(items, run)
	}
	return items, rows.Err()
}

func (s *Store) Events(ctx context.Context, id string) ([]Event, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT payload FROM events WHERE run=?
        ORDER BY t_ms,source,device,seq`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []Event{}
	for rows.Next() {
		var payload string
		if err := rows.Scan(&payload); err != nil {
			return nil, err
		}
		var e Event
		if err := DecodeJSON(strings.NewReader(payload), &e); err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	return events, rows.Err()
}

// Replace only the exact built-in data from afb1064. A different recording
// under the same key still triggers the normal conflict check and rollback.
func retireDemo(ctx context.Context, tx *sql.Tx) error {
	const reference = " WHERE origin IN ('design','design_target','design_estimate','design_selection','model_code','video_setting','prt_text','cubemx','firmware_derived')"
	const machine = " WHERE run='machine-mock-01' AND source='mock'"
	for _, old := range []struct{ table, where, columns, order, hash string }{
		{"events", machine, "payload", "device,seq", "3aa21b229d786fbdc2c15d056d69ead82eeb726c37c51cf6e0acc55d69730cfd"},
		{"signals", "", "json_array(signal,device,label,unit,kind,availability,description)", "signal", "ea94f56460e124fb66a721eac7627748ef9df64c3a71d287f0dc273e092dc838"},
		{"parameters", reference, "json_array(component,parameter,value,unit,origin,source)", "parameter,source", "baea122bfeda48211b9097b06cf5f09fe9905db8cb183acf62f4698f6869a636"},
	} {
		from := " FROM " + old.table + old.where
		rows, err := tx.QueryContext(ctx, "SELECT "+old.columns+from+" ORDER BY "+old.order)
		if err != nil {
			return err
		}
		h := sha256.New()
		for rows.Next() {
			var row string
			if err := rows.Scan(&row); err != nil {
				rows.Close()
				return err
			}
			fmt.Fprintln(h, row)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if fmt.Sprintf("%x", h.Sum(nil)) == old.hash {
			if _, err := tx.ExecContext(ctx, "DELETE"+from); err != nil {
				return err
			}
		}
	}
	return nil
}
