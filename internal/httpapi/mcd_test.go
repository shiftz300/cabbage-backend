package httpapi

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shiftz300/cabbage-backend/internal/mcd"
	"github.com/shiftz300/cabbage-backend/internal/replay"
)

func TestMCDTargetSwitch(t *testing.T) {
	c, err := mcd.LoadConfig("../../mcd/udp-nx12-monitoring.json")
	if err != nil {
		t.Fatal(err)
	}
	openPeer := func() *net.UDPConn {
		peer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		return peer
	}
	first, second := openPeer(), openPeer()
	defer first.Close()
	defer second.Close()
	c.Local, c.Remote = "127.0.0.1:0", first.LocalAddr().String()
	player := replay.New()
	a, err := mcd.Start(t.Context(), c, player, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	address, err := net.ResolveUDPAddr("udp4", a.State().Local)
	if err != nil {
		t.Fatal(err)
	}
	frame := make([]byte, c.RX.Bytes)
	frame[0] = 1
	if _, err := first.WriteToUDP(frame, address); err != nil {
		t.Fatal(err)
	}
	wait := func(want func(mcd.State) bool) mcd.State {
		t.Helper()
		for deadline := time.Now().Add(2 * time.Second); ; {
			s := a.State()
			if want(s) {
				return s
			}
			if time.Now().After(deadline) {
				t.Fatal("target state did not converge", s)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	before := wait(func(s mcd.State) bool { return s.Connected && s.RXPackets == 1 })
	handler := New(nil, player, a, nil)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/mcd/target",
		bytes.NewBufferString(`{"target":"`+second.LocalAddr().String()+`"}`))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	var changed mcd.State
	if err := json.Unmarshal(response.Body.Bytes(), &changed); err != nil || response.Code != 200 ||
		changed.Local != before.Local || changed.Target != second.LocalAddr().String() || changed.Connected ||
		changed.RXPackets != 0 {
		t.Fatal("target switch", response.Code, changed, err)
	}
	if _, err := first.WriteToUDP(frame, address); err != nil {
		t.Fatal(err)
	}
	wait(func(s mcd.State) bool { return s.Rejected == 1 && !s.Connected })
	frame[0], frame[1] = 0, 1
	if _, err := second.WriteToUDP(frame, address); err != nil {
		t.Fatal(err)
	}
	after := wait(func(s mcd.State) bool {
		return s.Connected && s.RXPackets == 1 && s.RXPeer == second.LocalAddr().String()
	})
	status := httptest.NewRecorder()
	handler.ServeHTTP(status, httptest.NewRequest(http.MethodGet, "/api/v1/mcd", nil))
	var current mcd.State
	if err := json.Unmarshal(status.Body.Bytes(), &current); err != nil || status.Code != 200 || !current.Connected || current.RXPackets != after.RXPackets || current.Feedback["udp_infeed_side_distancesensor_1_triggered"] != true {
		t.Fatal("HTTP feedback", current, err)
	}
	if after.Feedback["udp_infeed_entry_distancesensor_1_triggered"] != false ||
		after.Feedback["udp_infeed_side_distancesensor_1_triggered"] != true {
		t.Fatal("incorrect new peer feedback", after.Feedback)
	}
}

func TestMCDMotorCommands(t *testing.T) {
	config, err := mcd.LoadConfig("../../mcd/udp-nx12-control.json")
	if err != nil {
		t.Fatal(err)
	}
	peer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	config.Local, config.Remote = "127.0.0.1:0", peer.LocalAddr().String()
	player := replay.New()
	adapter, err := mcd.Start(t.Context(), config, player, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer adapter.Close()
	address, err := net.ResolveUDPAddr("udp4", adapter.State().Local)
	if err != nil {
		t.Fatal(err)
	}
	handler := New(nil, player, adapter, nil)
	command := func(id, body string, want int) mcd.State {
		t.Helper()
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodPut, "/api/v1/mcd/motors/"+id, strings.NewReader(body)))
		if response.Code != want {
			t.Fatalf("command %s: HTTP %d: %s", id, response.Code, response.Body.String())
		}
		var state mcd.State
		if want == 200 {
			if err := json.Unmarshal(response.Body.Bytes(), &state); err != nil {
				t.Fatal(err)
			}
		}
		return state
	}
	command("feed", `{"enabled":true}`, 409)
	command("feed", `{}`, 400)
	command("idle", `{"enabled":true}`, 409)
	// Match a complete command image; keep sending telemetry while checking commands.
	frame := make([]byte, 60)
	feedback := func() {
		t.Helper()
		if _, err := peer.WriteToUDP(frame, address); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(want func(mcd.State) bool) {
		t.Helper()
		for deadline := time.Now().Add(2 * time.Second); ; {
			if want(adapter.State()) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("state did not converge", adapter.State())
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	wire := func(want ...byte) {
		t.Helper()
		peer.SetReadDeadline(time.Now().Add(time.Second))
		var buf [16]byte
		for {
			n, _, err := peer.ReadFromUDP(buf[:])
			if err != nil {
				t.Fatal("waiting for command", want, err)
			}
			if bytes.Equal(buf[:n], want) {
				return
			}
		}
	}
	wire(0, 0)
	feedback()
	wait(func(s mcd.State) bool { return s.Connected })
	started := command("feed", `{"enabled":true}`, 200)
	if !started.MotorCommands["feed"] || len(started.MotorCommands) != 2 || started.MotorCommands["blade"] || player.State().Status != "idle" {
		t.Fatal("manual command state", started)
	}
	wire(1, 0)
	feedback()
	command("blade", `{"enabled":true}`, 200)
	wire(1, 1)
	feedback()
	command("roller", `{"enabled":true}`, 409)
	wire(1, 1)
	feedback()
	command("blade", `{"enabled":false}`, 200)
	wire(1, 0)
	// A feedback timeout clears pending enables and reconnecting never restores them.
	wait(func(s mcd.State) bool { return !s.Connected && !s.MotorCommands["feed"] && !s.MotorCommands["blade"] })
	wire(0, 0)
	feedback()
	wait(func(s mcd.State) bool { return s.Connected })
	wire(0, 0)
	command("blade", `{"enabled":true}`, 200)
	wire(0, 1)
	// Changing targets clears the old receiver's image and the new receiver starts at zero.
	nextPeer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer nextPeer.Close()
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/v1/mcd/target", strings.NewReader(`{"target":"`+nextPeer.LocalAddr().String()+`"}`)))
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	wire(0, 0)
	if adapter.State().MotorCommands["blade"] {
		t.Fatal("motor command carried over to new target")
	}
	command("blade", `{"enabled":true}`, 409)
}
