package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func testStore(t *testing.T, path string) *Store {
	t.Helper()
	s, err := openStore(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.db.Close() })
	return s
}

func TestPersistentImport(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "demo.db")
	s := testStore(t, path)
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}
	s = testStore(t, path)
	all, err := s.parameters(ctx, "")
	if err != nil || len(all) != 21 {
		t.Fatalf("params: %d %v", len(all), err)
	}
	cut, err := s.parameters(ctx, "cut")
	if err != nil || len(cut) != 17 {
		t.Fatalf("cut: %d %v", len(cut), err)
	}
	speeds := map[string]float64{}
	for _, p := range cut {
		if p.Component != "cut" || p.Source == "" {
			t.Fatal(p)
		}
		if p.Parameter == "belt_speed" && p.Unit == "mm/s" {
			speeds[p.Origin] = p.Value
		}
	}
	if !reflect.DeepEqual(speeds, map[string]float64{"design_target": 70, "design_estimate": 77, "video_setting": 97.075}) {
		t.Fatal(speeds)
	}
	runs, err := s.runs(ctx)
	if err != nil || len(runs) != 2 || runs[0] != (Run{"cut-mock-01", 4, 4100}) || runs[1].ID != "machine-mock-01" {
		t.Fatal(runs, err)
	}
	got, err := s.events(ctx, runs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	want, err := (JSONLSource{bytes.NewReader(demoEvents)}).ReadBatch(ctx)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal(got, err)
	}
}

func TestEventOrderAndRollback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recording.db")
	s := testStore(t, path)
	ctx := t.Context()
	const fixture = `{"v":1,"run":"r","source":"b","device":"cut","seq":1,"t_ms":5,"signal":"cut.other","value":1}
{"v":1,"run":"r","source":"a","device":"leaf","seq":1,"t_ms":5,"signal":"leaf.x","value":true}
{"v":1,"run":"r","source":"a","device":"cut","seq":2,"t_ms":5,"signal":"cut.other","value":false}
{"v":1,"run":"r","source":"a","device":"cut","seq":1,"t_ms":5,"signal":"cut.other","value":9007199254740993}
{"v":1,"run":"r","source":"b","device":"cut","seq":0,"t_ms":0,"signal":"cut.other","value":-0.5}
`
	load := func(data string) error { return s.importBatch(ctx, nil, JSONLSource{strings.NewReader(data)}) }
	if err := load(fixture + fixture); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}
	s = testStore(t, path)
	rows, err := s.events(ctx, "r")
	if err != nil || len(rows) != 5 {
		t.Fatal(rows, err)
	}
	var keys []string
	for _, e := range rows {
		keys = append(keys, fmt.Sprintf("%s/%s/%d", e.Source, e.Device, e.Seq))
	}
	if strings.Join(keys, " ") != "b/cut/0 a/cut/1 a/cut/2 a/leaf/1 b/cut/1" || rows[1].Value != json.Number("9007199254740993") {
		t.Fatal(rows)
	}
	bad := strings.ReplaceAll(fixture, `"run":"r"`, `"run":"other"`) + strings.Replace(fixture, "-0.5", "7", 1)
	if err := load(bad); err == nil {
		t.Fatal("accepted conflicting duplicate")
	}
	if rows, err := s.events(ctx, "other"); err != nil || len(rows) != 0 {
		t.Fatal("partial import", rows, err)
	}
}

func TestInvalidInput(t *testing.T) {
	line := strings.Split(string(demoEvents), "\n")[0]
	for _, pair := range [][2]string{
		{`"v":1`, `"v":2`}, {"cut-mock-01", ""}, {`"source":"mock"`, `"source":""`},
		{`"seq":1,`, ""}, {`"seq":1`, `"seq":-1`}, {`"t_ms":0`, `"t_ms":null`},
		{`"t_ms":0,`, ""}, {`"cut"`, `"other"`}, {"cut.entry", "leaf.entry"},
		{"true", "null"}, {"true", "1e999"}, {"true", `"on"`}, {"}", "} {}"}, {"}", `,"x":true}`},
	} {
		input := strings.Replace(line, pair[0], pair[1], 1)
		if _, err := (JSONLSource{strings.NewReader(input)}).ReadBatch(t.Context()); err == nil {
			t.Errorf("accepted %s", input)
		}
	}
	for _, input := range []string{"bad", strings.Replace(string(demoParameters), "35,", "NaN,", 1)} {
		if _, err := parseParameters([]byte(input)); err == nil {
			t.Error("accepted invalid CSV")
		}
	}
}

func TestV1Upgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	s := testStore(t, path)
	// Recreate the v1 schema with user data unrelated to either demo.
	_, err := s.db.Exec(`DROP TABLE signals;
        DELETE FROM events WHERE run='machine-mock-01';
        INSERT INTO parameters VALUES('cut','trial',1,'ms','custom','legacy');
        INSERT INTO events VALUES ('old','mock','leaf',0,0,'{"v":1,"run":"old","source":"mock","device":"leaf","seq":0,"t_ms":0,"signal":"leaf.x","value":false}');
        PRAGMA user_version=1;`)
	if err != nil {
		t.Fatal(err)
	}
	s.db.Close()
	s = testStore(t, path)
	var v int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&v); err != nil || v != 2 {
		t.Fatal(v, err)
	}
	defs, err := s.signals(t.Context())
	want, parseErr := parseSignals(demoSignals)
	if err != nil || parseErr != nil || !reflect.DeepEqual(defs, want) {
		t.Fatal(err, parseErr)
	}
	if events, err := s.events(t.Context(), "old"); err != nil || len(events) != 1 || events[0].Value != false {
		t.Fatal(events, err)
	}
	if params, err := s.parameters(t.Context(), ""); err != nil || len(params) != 22 {
		t.Fatal(len(params), err)
	}
}

func TestMachineCoverage(t *testing.T) {
	defs, err := parseSignals(demoSignals)
	if err != nil || len(defs) != 102 {
		t.Fatal(len(defs), err)
	}
	events, err := (JSONLSource{bytes.NewReader(machineEvents)}).ReadBatch(t.Context())
	if err != nil || len(events) != 545 {
		t.Fatal(len(events), err)
	}
	seen := map[string]bool{}
	for _, e := range events {
		if e.Run != "machine-mock-01" || e.Source != "mock" {
			t.Fatal(e)
		}
		seen[e.Signal] = true
	}
	for _, d := range defs {
		if seen[d.Signal] != (d.Availability != "unavailable") {
			t.Fatal(d.Signal, d.Availability)
		}
		delete(seen, d.Signal)
	}
	if len(seen) > 0 {
		t.Fatal("missing signal definitions", seen)
	}
}
