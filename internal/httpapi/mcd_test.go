package httpapi

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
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
