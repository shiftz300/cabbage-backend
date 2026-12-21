package httpapi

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

	"github.com/shiftz300/cabbage-backend/internal/mcd"
	"github.com/shiftz300/cabbage-backend/internal/replay"
	"github.com/shiftz300/cabbage-backend/internal/store"
)

func TestMCDRecordingAndReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recording.db")
	database, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	player := replay.New()
	recorder, err := mcd.NewRecordingManager(database.DB(), player)
	if err != nil {
		t.Fatal(err)
	}
	defer recorder.Close()
	c, err := mcd.LoadConfig("../mcd/testdata/udp-nx12.json")
	if err != nil {
		t.Fatal(err)
	}
	peer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	c.Local, c.Remote = "127.0.0.1:0", peer.LocalAddr().String()
	adapter, err := mcd.Start(t.Context(), c, player, recorder)
	if err != nil {
		t.Fatal(err)
	}
	defer adapter.Close()
	server := httptest.NewServer(New(database, player, adapter, recorder))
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
	var created mcd.RecordingInfo
	request("POST", "recordings", "", 201, &created)
	var conflict map[string]string
	request("POST", "recordings", "", 409, &conflict)
	request("POST", "target", `{"target":"127.0.0.1:50004"}`, 409, &conflict)
	var live struct{ Items []mcd.SignalDefinition }
	request("GET", "signals", "", 200, &live)
	if len(live.Items) != 271 || live.Items[1].Unit != "mm" || live.Items[1].Offset != 4 || live.Items[1].Scale != 1000 {
		t.Fatal("live manifest metadata", len(live.Items))
	}
	address, err := net.ResolveUDPAddr("udp4", adapter.State().Local)
	if err != nil {
		t.Fatal(err)
	}
	// Record more frames than the sampled WebSocket stream would publish.
	for i := 0; i < 6; i++ {
		packet := make([]byte, 1084)
		packet[0] = 1
		binary.BigEndian.PutUint32(packet[4:], math.Float32bits(float32(i)/100))
		if _, err := peer.WriteToUDP(packet, address); err != nil {
			t.Fatal(err)
		}
		time.Sleep(15 * time.Millisecond)
	}
	for deadline := time.Now().Add(time.Second); adapter.State().RXPackets < 6; {
		if time.Now().After(deadline) {
			t.Fatal("UDP capture did not complete")
		}
		time.Sleep(5 * time.Millisecond)
	}
	var saved mcd.RecordingInfo
	request("DELETE", "recording", "", 200, &saved)
	if saved.ID != created.ID || saved.FrameCount != 6 || saved.Status != "completed" || saved.DurationMS <= 0 {
		t.Fatal(saved)
	}
	var count int
	if err := database.DB().QueryRow("SELECT COUNT(*) FROM mcd_recording_frames WHERE recording_id=?", saved.ID).Scan(&count); err != nil || count != 6 {
		t.Fatal(count, err)
	}
	var dictionary struct{ Items []mcd.SignalDefinition }
	request("GET", "recordings/"+saved.ID+"/signals", "", 200, &dictionary)
	if len(dictionary.Items) != 271 || dictionary.Items[1].Unit != "mm" {
		t.Fatal("recording lost its field layout")
	}
	ch, unsub := player.Subscribe()
	defer unsub()
	var started mcd.ReplayFrame
	request("POST", "replay", `{"id":"`+saved.ID+`"}`, 200, &started)
	timeout := time.NewTimer(2 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case msg := <-ch:
			if msg.Type != "mcd_replay" {
				continue
			}
			state := msg.Data.(mcd.ReplayFrame)
			if state.Status == "completed" {
				got := state.Feedback["udp_infeed_entry_distancesensor_1_distance_mm"].(float64)
				if math.Abs(got-50) > 0.001 || state.Frame != 6 || state.PositionMS != saved.DurationMS {
					t.Fatal(state.ReplayProgress, got)
				}
				var list mcd.RecordingList
				request("GET", "recordings?current=1", "", 200, &list)
				if len(list.Items) != 1 || list.Items[0].FrameCount != 6 || list.Current == nil || list.Current.Status != "completed" {
					t.Fatal("saved recording not readable")
				}
				// Reopening the database retains the recording and layout.
				reopened, err := store.Open(t.Context(), path)
				if err != nil {
					t.Fatal(err)
				}
				defer reopened.Close()
				r, err := mcd.NewRecordingManager(reopened.DB(), player)
				if err != nil {
					t.Fatal(err)
				}
				defer r.Close()
				recovered, err := r.List(t.Context(), false)
				if err != nil || len(recovered.Items) != 1 || recovered.Items[0].ID != saved.ID || recovered.Items[0].FrameCount != 6 || recovered.Items[0].Status != "completed" {
					t.Fatal(recovered, err)
				}
				return
			}
		case <-timeout.C:
			t.Fatal("missing replay completion")
		}
	}
}
