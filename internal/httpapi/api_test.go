package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/shiftz300/cabbage-backend/internal/replay"
	"github.com/shiftz300/cabbage-backend/internal/store"
)

func TestHTTPAndLive(t *testing.T) {
	s := testStore(t, ":memory:")
	defs, err := s.Signals(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	player := replay.New(defs...)
	defer player.Stop()
	server := httptest.NewServer(New(s, player, nil, nil))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	base := server.URL + "/api/v1"
	request := func(method, path, body string, status int, dst any) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, base+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != status || !json.Valid(data) {
			t.Fatalf("%s %s: %d %s %v", method, path, res.StatusCode, data, err)
		}
		if dst != nil {
			if err := json.Unmarshal(data, dst); err != nil {
				t.Fatal(err)
			}
		}
	}
	request("GET", "/health", "", 200, nil)
	var params struct{ Items []store.Parameter }
	request("GET", "/parameters?component=leaf", "", 200, &params)
	if len(params.Items) != 3 {
		t.Fatal(params)
	}
	request("GET", "/parameters?component=absent", "", 200, &params)
	if params.Items == nil || len(params.Items) != 0 {
		t.Fatal(params)
	}
	var runs struct{ Items []store.Run }
	request("GET", "/runs", "", 200, &runs)
	if len(runs.Items) != 2 || runs.Items[0].ID != "cut-mock-01" || runs.Items[1].ID != "machine-mock-01" {
		t.Fatal(runs)
	}
	var catalog struct{ Items []store.Signal }
	request("GET", "/signals", "", 200, &catalog)
	if !reflect.DeepEqual(catalog.Items, defs) || len(defs) < 3 {
		t.Fatal("invalid dictionary")
	}
	request("GET", "/runs/missing/events", "", 404, nil)
	const slow = `{"run":"cut-mock-01","speed":0.01}`
	for _, bad := range []string{"", "null", "{}", slow + slow, `{"run":"cut-mock-01","speed":0}`, `{"run":"cut-mock-01","speed":1e-100}`, `{"run":"x","speed":-1}`, `{"run":"x","speed":1,"bad":1}`} {
		request("POST", "/replay", bad, 400, nil)
	}
	request("POST", "/replay", strings.Repeat(" ", 4097)+slow, 413, nil)
	request("POST", "/replay", `{"run":"missing","speed":1}`, 404, nil)
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(base, "http")+"/live", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	receive := func(kind string, dst any) {
		t.Helper()
		var msg struct {
			Type string
			Data json.RawMessage
		}
		if err := wsjson.Read(ctx, conn, &msg); err != nil {
			t.Fatal(err)
		}
		if msg.Type != kind {
			t.Fatalf("expected %s, got %s %s", kind, msg.Type, msg.Data)
		}
		if err := json.Unmarshal(msg.Data, dst); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := func(status string, n int) replay.Snapshot {
		t.Helper()
		var got replay.Snapshot
		receive("snapshot", &got)
		if got.Status != status || len(got.Signals) != len(defs) || len(got.SignalMeta) != n {
			t.Fatal(got)
		}
		return got
	}
	initial := snapshot("idle", 0)
	for _, d := range defs {
		if v, ok := initial.Signals[d.Signal]; !ok || v != nil {
			t.Fatal("missing null", d.Signal)
		}
	}
	request("POST", "/replay", slow, 200, nil)
	snapshot("playing", 0)
	var first store.Event
	receive("event", &first)
	if first.Source != "mock" || first.Seq != 1 {
		t.Fatal(first)
	}
	request("POST", "/replay", slow, 409, nil)
	request("DELETE", "/replay", "", 200, nil)
	snapshot("stopped", 1)
	request("DELETE", "/replay", "", 200, nil)
	var history struct{ Items []store.Event }
	request("GET", "/runs/cut-mock-01/events", "", 200, &history)
	if len(history.Items) != 4 {
		t.Fatal(history)
	}
	request("POST", "/replay", `{"run":"cut-mock-01","speed":100}`, 200, nil)
	snapshot("playing", 0)
	for _, e := range history.Items {
		var got store.Event
		receive("event", &got)
		if got != e {
			t.Fatalf("got %v, want %v", got, e)
		}
	}
	final := snapshot("completed", 3)
	var state replay.Snapshot
	request("GET", "/state", "", 200, &state)
	if !reflect.DeepEqual(state, final) {
		t.Fatal(state, final)
	}
	request("GET", "/runs/machine-mock-01/events", "", 200, &history)
	request("POST", "/replay", `{"run":"machine-mock-01","speed":10000}`, 200, nil)
	fresh := snapshot("playing", 0)
	if fresh.Signals["cut.entry_active"] != nil {
		t.Fatal("carried old value")
	}
	expected := map[string]store.Event{}
	for _, e := range history.Items {
		var got store.Event
		receive("event", &got)
		if got != e || e.Source != "mock" {
			t.Fatal(got, e)
		}
		expected[e.Signal] = e
	}
	machine := snapshot("completed", len(expected))
	for name, e := range expected {
		if machine.Signals[name] != e.Value || machine.SignalMeta[name] != (replay.SignalMeta{Source: e.Source, Device: e.Device, Seq: e.Seq, TimeMS: e.TimeMS}) {
			t.Fatal(name)
		}
	}
	var latest replay.Snapshot
	request("GET", "/state", "", 200, &latest)
	if !reflect.DeepEqual(latest, machine) {
		t.Fatal("state mismatch")
	}
	s.Close()
	request("GET", "/health", "", 503, nil)
}

func TestEmbeddedConsole(t *testing.T) {
	handler := New(nil, nil, nil, nil)
	for _, tc := range []struct{ path, mime, content string }{
		{"/", "text/html", "cabbage-backend"},
		{"/web/demo.css", "text/css", ".snapshot"},
		{"/web/demo.js", "text/javascript", "new WebSocket"},
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", tc.path, nil))
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), tc.mime) || !strings.Contains(w.Body.String(), tc.content) {
			t.Errorf("%s: %d %s", tc.path, w.Code, w.Header().Get("Content-Type"))
		}
	}
}

func TestConsoleStream(t *testing.T) {
	messages := make(chan replay.Message, 2)
	messages <- replay.Message{Type: "snapshot", Data: replay.New().State()}
	messages <- replay.Message{Type: "event", Data: map[string]any{"value": false}}
	close(messages)
	var out strings.Builder
	if err := replay.WriteStream(t.Context(), &out, messages); err == nil {
		t.Fatal("missing overflow error")
	}
	if out.String() != `{"type":"snapshot","data":{"run":"","status":"idle","signals":{},"signal_meta":{}}}
{"type":"event","data":{"value":false}}
` {
		t.Fatal(out.String())
	}
}

func testStore(t *testing.T, path string) *store.Store {
	t.Helper()
	s, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}
