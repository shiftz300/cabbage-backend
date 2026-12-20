package main

import (
	"encoding/binary"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCabbageTelemetryManifest(t *testing.T) {
	c, err := loadMCDConfig("mcd/udp-nx12.json")
	if err != nil {
		t.Fatal(err)
	}
	if c.ByteOrder != "big" || c.RX.Bytes != 1084 || len(c.RX.Fields) != 271 || c.TX.Bytes != 0 {
		t.Fatal("unexpected NX manifest format")
	}
	buf := make([]byte, c.RX.Bytes)
	buf[0] = 1
	binary.BigEndian.PutUint32(buf[4:], math.Float32bits(0.09))
	binary.BigEndian.PutUint32(buf[12:], math.Float32bits(0.248))
	binary.BigEndian.PutUint32(buf[16:], math.Float32bits(-0.25))
	binary.BigEndian.PutUint32(buf[384:], math.Float32bits(float32(2*math.Pi)))
	binary.BigEndian.PutUint32(buf[1080:], math.Float32bits(float32(math.NaN())))
	values, err := c.RX.decode(buf, binary.BigEndian)
	if err != nil {
		t.Fatal(err)
	}
	if len(values) != 271 || values["udp_infeed_entry_distancesensor_1_triggered"] != true ||
		values["udp_infeed_side_distancesensor_1_triggered"] != false || values["udp_test_block_com_z_mm"] != nil {
		t.Fatal("unexpected decoded values")
	}
	expect := map[string]float64{
		"udp_infeed_entry_distancesensor_1_distance_mm": 90,
		"udp_infeed_side_distancesensor_1_distance_mm":  248,
		"udp_belt_transportsurface_parallel_speed_mm_s": -250,
		"udp_sprocket_motor_hingejoint_1_speed_deg_s":   360,
	}
	for signal, want := range expect {
		got, ok := values[signal].(float64)
		if !ok || math.Abs(got-want) > 0.001 {
			t.Fatalf("%s: got %v, want %v", signal, values[signal], want)
		}
	}
	handler := (&API{}).routesWithMCD(&mcdAdapter{config: c})
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/mcd/signals", nil))
	var body struct{ Items []mcdSignalDefinition }
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil || recorder.Code != 200 || len(body.Items) != 271 {
		t.Fatal("manifest metadata response", err, recorder.Code, len(body.Items))
	}
	d := body.Items[1]
	if d.Signal != "udp_infeed_entry_distancesensor_1_distance_mm" || d.Unit != "mm" || d.Offset != 4 || d.Scale != 1000 {
		t.Fatal(d)
	}
}

func TestElectricalMCDManifest(t *testing.T) {
	c, err := loadMCDConfig("mcd/udp-nx12-electrical.json")
	if err != nil {
		t.Fatal(err)
	}
	if c.RX.Bytes != 2 || len(c.RX.Fields) != 2 || c.TX.Bytes != 0 {
		t.Fatal("unexpected electrical manifest")
	}
	for _, test := range []struct {
		data        []byte
		entry, side bool
	}{
		{[]byte{0, 0}, false, false},
		{[]byte{1, 0}, true, false},
		{[]byte{0, 1}, false, true},
		{[]byte{1, 1}, true, true},
	} {
		got, err := c.RX.decode(test.data, binary.BigEndian)
		if err != nil || got["udp_infeed_entry_distancesensor_1_triggered"] != test.entry ||
			got["udp_infeed_side_distancesensor_1_triggered"] != test.side {
			t.Fatalf("frame %x: %v %v", test.data, got, err)
		}
	}
}
