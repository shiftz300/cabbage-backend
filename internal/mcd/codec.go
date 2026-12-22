package mcd

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"

	"github.com/shiftz300/cabbage-backend/internal/replay"
	"github.com/shiftz300/cabbage-backend/internal/store"
)

// Offsets are zero-based within each independent UDP data area.
type mcdLayout struct {
	Bytes       int        `json:"bytes"`
	Fields      []mcdField `json:"fields"`
	scales      map[string]float64
	definitions []SignalDefinition
}

type mcdField struct {
	Signal string `json:"signal"`
	Type   string `json:"type"`
	Offset int    `json:"offset"`
	Bit    int    `json:"bit"`
}

func (l mcdLayout) validate() error {
	if l.Bytes < 1 || l.Bytes > 65507 || len(l.Fields) == 0 {
		return fmt.Errorf("expected 1..65507 bytes and at least one field")
	}
	sizes := map[string]int{"BOOL": 1, "BYTE": 1, "WORD": 2, "INT": 2, "DWORD": 4, "DINT": 4, "REAL": 4, "LREAL": 8, "DREAL": 8}
	used := make([]byte, l.Bytes)
	names := make(map[string]bool)
	for _, f := range l.Fields {
		size := sizes[f.Type]
		if !store.ValidID(f.Signal) || names[f.Signal] {
			return fmt.Errorf("invalid or duplicate signal %q", f.Signal)
		}
		names[f.Signal] = true
		if size == 0 || f.Offset < 0 || f.Offset > l.Bytes-size ||
			f.Bit < 0 || f.Bit > 7 || (f.Type != "BOOL" && f.Bit != 0) {
			return fmt.Errorf("invalid type or offset for %s", f.Signal)
		}
		mask := byte(0xff)
		if f.Type == "BOOL" {
			mask = 1 << f.Bit
		}
		for i := f.Offset; i < f.Offset+size; i++ {
			if used[i]&mask != 0 {
				return fmt.Errorf("overlapping field %s", f.Signal)
			}
			used[i] |= mask
		}
	}
	return nil
}

// Manual motor commands are independent of legacy replay outputs.
func (l mcdLayout) encode(buf []byte, order binary.ByteOrder, s replay.Snapshot, motors map[string]bool) error {
	clear(buf)
	for _, f := range l.Fields {
		var v any
		if id := motorID(f.Signal); id != "" {
			v = motors[id]
		} else if s.Status == "playing" {
			v = s.Signals[f.Signal]
			if f.Signal == "playing" {
				v = true
			}
		}
		if v != nil && !f.put(buf[f.Offset:], order, v) {
			clear(buf)
			return fmt.Errorf("cannot encode %s as %s", f.Signal, f.Type)
		}
	}
	return nil
}

func (f mcdField) put(b []byte, order binary.ByteOrder, v any) bool {
	if f.Type == "BOOL" {
		flag, ok := v.(bool)
		if flag {
			b[0] |= 1 << f.Bit
		}
		return ok
	}
	// The JSONL and SQLite readers both preserve numbers as json.Number.
	number, ok := v.(json.Number)
	if !ok {
		return false
	}
	n, err := number.Float64()
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return false
	}
	switch f.Type {
	case "BYTE":
		if n != math.Trunc(n) || n < 0 || n > math.MaxUint8 {
			return false
		}
		b[0] = byte(n)
	case "WORD":
		if n != math.Trunc(n) || n < 0 || n > math.MaxUint16 {
			return false
		}
		order.PutUint16(b, uint16(n))
	case "DWORD":
		if n != math.Trunc(n) || n < 0 || n > math.MaxUint32 {
			return false
		}
		order.PutUint32(b, uint32(n))
	case "INT":
		if n != math.Trunc(n) || n < math.MinInt16 || n > math.MaxInt16 {
			return false
		}
		order.PutUint16(b, uint16(int16(n)))
	case "DINT":
		if n != math.Trunc(n) || n < math.MinInt32 || n > math.MaxInt32 {
			return false
		}
		order.PutUint32(b, uint32(int32(n)))
	case "REAL":
		if math.Abs(n) > math.MaxFloat32 {
			return false
		}
		order.PutUint32(b, math.Float32bits(float32(n)))
	case "LREAL", "DREAL":
		order.PutUint64(b, math.Float64bits(n))
	}
	return true
}

func (l mcdLayout) decode(buf []byte, order binary.ByteOrder) (map[string]any, error) {
	if len(buf) != l.Bytes {
		return nil, fmt.Errorf("received %d bytes, want %d", len(buf), l.Bytes)
	}
	values := make(map[string]any, len(l.Fields))
	for _, f := range l.Fields {
		b := buf[f.Offset:]
		var n float64
		switch f.Type {
		case "BOOL":
			values[f.Signal] = b[0]&(1<<f.Bit) != 0
			continue
		case "BYTE":
			n = float64(b[0])
		case "WORD":
			n = float64(order.Uint16(b))
		case "DWORD":
			n = float64(order.Uint32(b))
		case "INT":
			n = float64(int16(order.Uint16(b)))
		case "DINT":
			n = float64(int32(order.Uint32(b)))
		case "REAL":
			n = float64(math.Float32frombits(order.Uint32(b)))
		case "LREAL", "DREAL":
			n = math.Float64frombits(order.Uint64(b))
		}
		scale, converted := l.scales[f.Signal]
		if converted {
			n *= scale
		}
		if math.IsNaN(n) || math.IsInf(n, 0) {
			// NX's exported receiver treats an unavailable numeric sample as null.
			if converted {
				values[f.Signal] = nil
				continue
			}
			return nil, fmt.Errorf("non-finite %s", f.Signal)
		}
		values[f.Signal] = n
	}
	return values, nil
}
