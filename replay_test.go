package main

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
	"testing/synctest"
	"time"
)

func TestReplayTiming(t *testing.T) {
	events, err := (JSONLSource{bytes.NewReader(demoEvents)}).ReadBatch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		player := newPlayer()
		messages, closeSub := player.subscribe()
		defer closeSub()
		if msg := <-messages; msg.Type != "snapshot" || msg.Data.(Snapshot).Status != "idle" {
			t.Fatal(msg)
		}
		start := time.Now()
		if _, err := player.start(events, 2); err != nil {
			t.Fatal(err)
		}
		playing := (<-messages).Data.(Snapshot)
		for i, ms := range []int{0, 1000, 1300, 2050} {
			msg := <-messages
			if msg.Type != "event" || msg.Data != events[i] || time.Since(start) != time.Duration(ms)*time.Millisecond {
				t.Fatal(msg, time.Since(start))
			}
		}
		final := (<-messages).Data.(Snapshot)
		want := map[string]any{"cut.entry_active": true, "cut.ir2_active": true, "cut.blade_enable_cmd": false}
		if playing.Status != "playing" || len(playing.Signals) != 0 || final.Status != "completed" || !reflect.DeepEqual(final.Signals, want) {
			t.Fatal(playing, final)
		}
	})
}

func TestStopRestartAndUnknownSignals(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPlayer()
		one := Event{Run: "old", Signal: "cut.entry_active", Value: true}
		two := Event{Run: "old", Signal: "cut.ir2_active", Value: true, TimeMS: 100}
		if _, err := p.start([]Event{one, two}, 1); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if _, err := p.start([]Event{one}, 1); err != errBusy {
			t.Fatal(err)
		}
		if state := p.stop(); state.Status != "stopped" || len(state.Signals) != 1 {
			t.Fatal(state)
		}
		ch, unsub := p.subscribe()
		defer unsub()
		<-ch
		unknown := Event{Run: "new", Signal: "cut.unknown", Source: "mock", Device: "cut", Seq: 1, Value: json.Number("0.25"), TimeMS: 200}
		if _, err := p.start([]Event{unknown}, 1); err != nil {
			t.Fatal(err)
		}
		if start := (<-ch).Data.(Snapshot); len(start.Signals) != 0 {
			t.Fatal(start)
		}
		time.Sleep(150 * time.Millisecond)
		if state := p.state(); state.Status != "playing" || len(state.Signals) != 0 {
			t.Fatal(state)
		}
		if msg := <-ch; msg.Type != "event" || msg.Data != unknown {
			t.Fatal(msg)
		}
		if state := (<-ch).Data.(Snapshot); state.Status != "completed" || state.Run != "new" || len(state.Signals) != 1 || state.Signals[unknown.Signal] != unknown.Value || state.SignalMeta[unknown.Signal] != (SignalMeta{"mock", "cut", 1, 200}) {
			t.Fatal(state)
		}
	})
}

func TestSlowViewer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPlayer()
		ch, unsub := p.subscribe()
		defer unsub()
		if _, err := p.start(make([]Event, 1200), 1); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if p.state().Status != "completed" {
			t.Fatal("viewer blocked replay")
		}
		for range ch {
		}
	})
}

func TestHardwareDictionaryRejectsUnsupportedRun(t *testing.T) {
	p := newPlayer(Signal{Signal: "cut.conveyor.pwm"})
	_, err := p.start([]Event{{Run: "legacy", Signal: "cut.conveyor.pwm"}, {Run: "legacy", Signal: "cut.conveyor.actual_rpm"}}, 1)
	if err == nil || p.state().Status != "idle" || len(p.state().Signals) != 1 {
		t.Fatal("legacy fields leaked into the hardware snapshot")
	}
}
