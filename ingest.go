package main

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

//go:embed demo/parameters.csv
var demoParameters []byte

//go:embed demo/cut-example.jsonl
var demoEvents []byte

//go:embed demo/signals.csv
var demoSignals []byte

//go:embed demo/machine-example.jsonl
var machineEvents []byte

type Signal struct {
	Signal       string `json:"signal"`
	Device       string `json:"device"`
	Label        string `json:"label"`
	Unit         string `json:"unit"`
	Kind         string `json:"kind"`
	Availability string `json:"availability"`
	Description  string `json:"description"`
}

func parseSignals(data []byte) ([]Signal, error) {
	rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil {
		return nil, err
	}
	if len(rows) < 2 || !slices.Equal(rows[0], []string{"signal", "device", "label", "unit", "kind", "availability", "description"}) {
		return nil, errors.New("invalid signals CSV header or empty dictionary")
	}
	seen := map[string]bool{}
	var signals []Signal
	for i, row := range rows[1:] {
		d := Signal{row[0], row[1], row[2], row[3], row[4], row[5], row[6]}
		if !validSignal(d.Device, d.Signal) || seen[d.Signal] || d.Label == "" || d.Kind == "" || d.Availability == "" {
			return nil, fmt.Errorf("invalid or duplicate signal at line %d: %s", i+2, d.Signal)
		}
		signals = append(signals, d)
		seen[d.Signal] = true
	}
	return signals, nil
}

func validSignal(device, signal string) bool {
	prefix, name, ok := strings.Cut(signal, ".")
	return (device == "cut" || device == "leaf" || device == "pack") && ok && prefix == device && validID.MatchString(name)
}

type Parameter struct {
	Component string  `json:"component"`
	Parameter string  `json:"parameter"`
	Value     float64 `json:"value"`
	Unit      string  `json:"unit"`
	Origin    string  `json:"origin"`
	Source    string  `json:"source"`
}

func parseParameters(data []byte) ([]Parameter, error) {
	r := csv.NewReader(bytes.NewReader(data))
	header, err := r.Read()
	if err != nil || !slices.Equal(header, []string{"component", "parameter", "value", "unit", "origin", "source"}) {
		return nil, errors.New("invalid parameters CSV header")
	}
	var params []Parameter
	for line := 2; ; line++ {
		row, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		for _, field := range row {
			if strings.TrimSpace(field) == "" {
				return nil, fmt.Errorf("empty field in parameter %d", line)
			}
		}
		value, err := strconv.ParseFloat(row[2], 64)
		if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
			return nil, fmt.Errorf("invalid value in parameter %d", line)
		}
		params = append(params, Parameter{row[0], row[1], value, row[3], row[4], row[5]})
	}
	if len(params) == 0 {
		return nil, errors.New("empty parameter table")
	}
	return params, nil
}

type Event struct {
	Version int    `json:"v"`
	Run     string `json:"run"`
	Source  string `json:"source"`
	Device  string `json:"device"`
	Seq     int64  `json:"seq"`
	TimeMS  int64  `json:"t_ms"`
	Signal  string `json:"signal"`
	Value   any    `json:"value"`
}

var validID = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]{0,127}$`)

func (e Event) validate() error {
	if e.Version != 1 || !validID.MatchString(e.Run) || !validID.MatchString(e.Source) || e.Seq < 0 || e.TimeMS < 0 {
		return errors.New("invalid v, run, source, seq or t_ms")
	}
	if !validSignal(e.Device, e.Signal) {
		return errors.New("signal must be qualified by a valid device")
	}
	switch v := e.Value.(type) {
	case bool:
		return nil
	case json.Number:
		if _, err := v.Float64(); err == nil {
			return nil
		}
	}
	return errors.New("value must be a boolean or finite number")
}

func decodeJSON(r io.Reader, dst any) error {
	dec := json.NewDecoder(r)
	dec.UseNumber()
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		if err != nil {
			return err
		}
		return errors.New("expected one JSON object")
	}
	return nil
}

// EventSource supplies a bounded batch. A future bus master can emit a
// decoded poll batch here without holding a DB transaction during serial I/O.
type EventSource interface {
	ReadBatch(context.Context) ([]Event, error)
}

type JSONLSource struct{ Reader io.Reader }

func (s JSONLSource) ReadBatch(ctx context.Context) ([]Event, error) {
	scanner := bufio.NewScanner(s.Reader)
	var events []Event
	for line := 1; scanner.Scan(); line++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(bytes.TrimSpace(scanner.Bytes())) == 0 {
			continue
		}
		// Negative sentinels distinguish missing/null fields from valid zeroes.
		e := Event{Seq: -1, TimeMS: -1}
		if err := decodeJSON(bytes.NewReader(scanner.Bytes()), &e); err != nil {
			return nil, fmt.Errorf("event line %d: %w", line, err)
		}
		if err := e.validate(); err != nil {
			return nil, fmt.Errorf("event line %d: %w", line, err)
		}
		events = append(events, e)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(events) == 0 {
		return nil, errors.New("empty event batch")
	}
	return events, nil
}
