package main

import (
	"encoding/binary"
	"encoding/json"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMCDRecordingAndReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recording.db")
	store, err := openStore(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	player := newPlayer()
	recorder, err := newMCDRecordingManager(store.db, player)
	if err != nil {
		t.Fatal(err)
	}
	defer recorder.close()
	c, err := loadMCDConfig("mcd/udp-nx12.json")
	if err != nil {
		t.Fatal(err)
	}
	peer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	c.Local, c.Remote = "127.0.0.1:0", peer.LocalAddr().String()
	adapter, err := startMCDWithRecorder(t.Context(), c, player, recorder)
	if err != nil {
		t.Fatal(err)
	}
	defer adapter.close()
	server := httptest.NewServer((&API{store: store, player: player}).routesWithMCDRecorder(adapter, recorder))
	defer server.Close()
	request := func(method, path, body string, want int, dest any) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, server.URL+"/api/v1/mcd/"+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if err := json.NewDecoder(res.Body).Decode(dest); err != nil || res.StatusCode != want {
			t.Fatalf("%s: %d %v", path, res.StatusCode, err)
		}
	}
	var created mcdRecordingInfo
	request("POST", "recordings", "", 201, &created)
	var conflict map[string]string
	request("POST", "recordings", "", 409, &conflict)
	request("POST", "target", `{"target":"127.0.0.1:50004"}`, 409, &conflict)
	// Record more frames than the sampled WebSocket stream would publish.
	for i := 0; i < 6; i++ {
		packet := make([]byte, 1084)
		packet[0] = 1
		binary.BigEndian.PutUint32(packet[4:], math.Float32bits(float32(i)/100))
		if _, err := peer.WriteToUDP(packet, adapter.conn.LocalAddr().(*net.UDPAddr)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(15 * time.Millisecond)
	}
	for deadline := time.Now().Add(time.Second); adapter.state().RXPackets < 6; {
		if time.Now().After(deadline) {
			t.Fatal("UDP capture did not complete")
		}
		time.Sleep(5 * time.Millisecond)
	}
	var saved mcdRecordingInfo
	request("DELETE", "recording", "", 200, &saved)
	if saved.ID != created.ID || saved.FrameCount != 6 || saved.Status != "completed" || saved.DurationMS <= 0 {
		t.Fatal(saved)
	}
	var count int
	if err := store.db.QueryRow("SELECT COUNT(*) FROM mcd_recording_frames WHERE recording_id=?", saved.ID).Scan(&count); err != nil || count != 6 {
		t.Fatal(count, err)
	}
	var dictionary struct{ Items []mcdSignalDefinition }
	request("GET", "recordings/"+saved.ID+"/signals", "", 200, &dictionary)
	if len(dictionary.Items) != 271 || dictionary.Items[1].Unit != "mm" {
		t.Fatal("recording lost its field layout")
	}
	ch, unsub := player.subscribe()
	defer unsub()
	var started mcdReplayFrame
	request("POST", "replay", `{"id":"`+saved.ID+`"}`, 200, &started)
	timeout := time.NewTimer(2 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case msg := <-ch:
			if msg.Type != "mcd_replay" {
				continue
			}
			state := msg.Data.(mcdReplayFrame)
			if state.Status == "completed" {
				got := state.Feedback["udp_infeed_entry_distancesensor_1_distance_mm"].(float64)
				if math.Abs(got-50) > 0.001 || state.Frame != 6 || state.PositionMS != saved.DurationMS {
					t.Fatal(state.mcdReplayProgress, got)
				}
				var list mcdRecordingList
				request("GET", "recordings?current=1", "", 200, &list)
				if len(list.Items) != 1 || list.Items[0].FrameCount != 6 || list.Current == nil || list.Current.Status != "completed" {
					t.Fatal("saved recording not readable")
				}
				// Reopening the database retains the recording and layout.
				reopened, err := openStore(t.Context(), path)
				if err != nil {
					t.Fatal(err)
				}
				defer reopened.db.Close()
				r, err := newMCDRecordingManager(reopened.db, player)
				if err != nil {
					t.Fatal(err)
				}
				defer r.close()
				recovered, _, err := r.recording(t.Context(), saved.ID)
				if err != nil || recovered.FrameCount != 6 || recovered.Status != "completed" {
					t.Fatal(recovered, err)
				}
				return
			}
		case <-timeout.C:
			t.Fatal("missing replay completion")
		}
	}
}
