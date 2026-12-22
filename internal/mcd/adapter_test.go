package mcd

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"math"
	"net"
	"reflect"
	"testing"
	"time"

	"github.com/shiftz300/cabbage-backend/internal/replay"
	"github.com/shiftz300/cabbage-backend/internal/store"
)

func TestMCDLayout(t *testing.T) {
	l := mcdLayout{Bytes: 19, Fields: []mcdField{
		{"playing", "BOOL", 0, 0}, {"cut.blade_enable_cmd", "BOOL", 0, 7},
		{"int", "INT", 1, 0}, {"dint", "DINT", 3, 0},
		{"real", "REAL", 7, 0}, {"double", "LREAL", 11, 0},
	}}
	if err := l.validate(); err != nil {
		t.Fatal(err)
	}
	s := replay.Snapshot{Status: "playing", Signals: map[string]any{
		"cut.blade_enable_cmd": true, "int": json.Number("-32768"),
		"dint": json.Number("-200000"), "real": json.Number("1.5"), "double": json.Number("-0.125"),
	}}
	want := map[string]any{"playing": true, "cut.blade_enable_cmd": true,
		"int": float64(-32768), "dint": float64(-200000), "real": 1.5, "double": -0.125}
	for _, order := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
		buf := make([]byte, l.Bytes)
		if err := l.encode(buf, order, s, nil); err != nil {
			t.Fatal(err)
		}
		if buf[0] != 0x81 || order.Uint32(buf[7:]) != math.Float32bits(1.5) {
			t.Fatalf("bad wire image: %x", buf)
		}
		got, err := l.decode(buf, order)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("decode: %v %v", got, err)
		}
		order.PutUint32(buf[7:], math.Float32bits(float32(math.NaN())))
		if _, err := l.decode(buf, order); err == nil {
			t.Fatal("accepted NaN")
		}
		if _, err := l.decode(buf[:18], order); err == nil {
			t.Fatal("accepted short frame")
		}
		if err := l.encode(buf, order, replay.Snapshot{Status: "stopped"}, nil); err != nil || !bytes.Equal(buf, make([]byte, l.Bytes)) {
			t.Fatal("nonzero stopped output", buf, err)
		}
	}
	l.Fields = append(l.Fields, mcdField{"overlap", "BOOL", 7, 0})
	if err := l.validate(); err == nil {
		t.Fatal("accepted overlapping field")
	}
}

func TestMCDUDPReplayAndFeedback(t *testing.T) {
	c, err := LoadConfig("testdata/udp.json")
	if err != nil {
		t.Fatal(err)
	}
	dictionary := testDictionary(t)
	p := replay.New(dictionary...)
	defer p.Stop()
	peer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	c.Local, c.Remote = "127.0.0.1:0", peer.LocalAddr().String()
	c.IntervalMS, c.TimeoutMS = 10, 500
	a, err := Start(t.Context(), c, p, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ch, unsubscribe := p.Subscribe()
	defer unsubscribe()
	receiveOutput := func(expected []byte) {
		t.Helper()
		peer.SetReadDeadline(time.Now().Add(2 * time.Second))
		buf := make([]byte, 64)
		for {
			n, _, err := peer.ReadFromUDP(buf)
			if err != nil {
				t.Fatalf("waiting for %x: %v", expected, err)
			}
			if bytes.Equal(buf[:n], expected) {
				return
			}
		}
	}
	receiveOutput(make([]byte, 8))
	events := []store.Event{
		{Version: 1, Run: "test", Source: "mock", Device: "cut", Seq: 1, Signal: "cut.blade_enable_cmd", Value: true},
		{Version: 1, Run: "test", Source: "mock", Device: "cut", Seq: 2, Signal: "cut.conveyor.enabled", Value: true},
		{Version: 1, Run: "test", Source: "mock", Device: "cut", Seq: 3, Signal: "cut.conveyor.pwm", Value: json.Number("0.5")},
		{Version: 1, Run: "test", Source: "mock", Device: "cut", Seq: 4, TimeMS: 5000, Signal: "cut.blade_enable_cmd", Value: false},
	}
	if _, err := p.Start(events, 1); err != nil {
		t.Fatal(err)
	}
	receiveOutput([]byte{1, 1, 1, 0, 0, 0, 0, 0x3f})
	addr := a.conn.LocalAddr().(*net.UDPAddr)
	feedback := []byte{1, 0, 1, 0, 0, 0, 0x28, 0xc2} // -42.0 REAL
	// A packet from a different source port must never update feedback.
	stranger, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer stranger.Close()
	if _, err := stranger.WriteToUDP(feedback, addr); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Second); ; {
		state := a.State()
		if state.Rejected == 1 {
			if state.Connected || state.RXPackets != 0 {
				t.Fatal("accepted unconfigured sender", state)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("unconfigured sender not rejected", state)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := peer.WriteToUDP(feedback, addr); err != nil {
		t.Fatal(err)
	}
	wanted := map[string]any{"echo": true, "entry": false, "side": true, "roller_rpm": float64(-42)}
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	received := false
	for !received {
		select {
		case m := <-ch:
			if m.Type == "mcd" {
				s := m.Data.(State)
				received = s.Connected && reflect.DeepEqual(s.Feedback, wanted)
			}
		case <-timer.C:
			t.Fatal("feedback event missing", a.State())
		}
	}
	state := a.State()
	if !state.Connected || !reflect.DeepEqual(state.Feedback, wanted) {
		t.Fatal("feedback state", state)
	}
	if p.State().Signals["cut.entry_active"] != nil {
		t.Fatal("simulation feedback overwrote replay snapshot")
	}
	if _, err := peer.WriteToUDP([]byte{1}, addr); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Second); ; {
		state := a.State()
		if !state.Connected && state.Rejected == 2 && state.Feedback["roller_rpm"] == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timeout or malformed packet handling", state)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := peer.WriteToUDP(feedback, addr); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Second); ; {
		state := a.State()
		if state.Connected && reflect.DeepEqual(state.Feedback, wanted) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("did not reconnect", state)
		}
		time.Sleep(5 * time.Millisecond)
	}
	p.Stop()
	receiveOutput(make([]byte, 8))
}

func TestMCDAutoPeer(t *testing.T) {
	c, err := LoadConfig("testdata/udp.json")
	if err != nil {
		t.Fatal(err)
	}
	dictionary := testDictionary(t)
	peer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	sender, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	_, port, _ := net.SplitHostPort(peer.LocalAddr().String())
	c.Local, c.Remote = "127.0.0.1:0", "auto:"+port
	a, err := Start(t.Context(), c, replay.New(dictionary...), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	addr := a.conn.LocalAddr().(*net.UDPAddr)
	if _, err := sender.WriteToUDP([]byte{1}, addr); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Second); ; {
		state := a.State()
		if state.Rejected == 1 {
			if state.Remote != c.Remote || state.Connected || state.TXPackets != 0 {
				t.Fatal("malformed packet pinned peer", state)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("malformed packet not rejected", state)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := sender.WriteToUDP(make([]byte, c.RX.Bytes), addr); err != nil {
		t.Fatal(err)
	}
	peer.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 64)
	n, _, err := peer.ReadFromUDP(buf)
	if err != nil || n != c.TX.Bytes || !bytes.Equal(buf[:n], make([]byte, c.TX.Bytes)) {
		t.Fatal("automatic peer response", n, err)
	}
	for deadline := time.Now().Add(time.Second); ; {
		state := a.State()
		if state.Remote == peer.LocalAddr().String() && state.RXPeer == sender.LocalAddr().String() && state.Connected && state.TXPackets > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("peer not pinned", state)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestMCDReceiveOnly(t *testing.T) {
	c, err := LoadConfig("testdata/udp.json")
	if err != nil {
		t.Fatal(err)
	}
	peer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	c.Local, c.Remote = "127.0.0.1:0", peer.LocalAddr().String()
	c.TX = mcdLayout{}
	c.ByteOrder = "big"
	c.RX = mcdLayout{Bytes: 4, Fields: []mcdField{{Signal: "word_000", Type: "REAL"}}}
	a, err := Start(t.Context(), c, replay.New(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := peer.WriteToUDP([]byte{0x42, 0x28, 0, 0}, a.conn.LocalAddr().(*net.UDPAddr)); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Second); ; {
		state := a.State()
		if state.Connected {
			if !state.ReceiveOnly || state.Feedback["word_000"] != float64(42) || state.TXPackets != 0 {
				t.Fatal("invalid receive-only state", state)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("receive-only feedback missing", state)
		}
		time.Sleep(5 * time.Millisecond)
	}
	peer.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	buf := make([]byte, 8)
	if _, _, err := peer.ReadFromUDP(buf); err == nil {
		t.Fatal("receive-only adapter sent a packet")
	}
}

func testDictionary(t *testing.T) []store.Signal {
	t.Helper()
	db, err := store.Open(t.Context(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	dictionary, err := db.Signals(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return dictionary
}
