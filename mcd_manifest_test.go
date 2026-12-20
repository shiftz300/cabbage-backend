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

func TestMonitoringMCDManifest(t *testing.T) {
	c, err := loadMCDConfig("mcd/udp-nx12-monitoring.json")
	if err != nil {
		t.Fatal(err)
	}
	if c.ByteOrder != "big" || c.RX.Bytes != 60 || len(c.RX.Fields) != 16 || c.TX.Bytes != 0 {
		t.Fatal("unexpected monitoring packet layout")
	}
	buf := make([]byte, 60)
	buf[0], buf[1], buf[2], buf[3] = 1, 0, 0xff, 0xff
	for offset, raw := range map[int]float32{
		4: 0.09, 8: 0.248, 12: -0.25, 16: float32(5 * math.Pi),
		20: float32(-5 * math.Pi), 24: float32(4 * math.Pi), 28: float32(4 * math.Pi),
		32: float32(math.Pi), 36: float32(-math.Pi), 40: float32(math.Pi / 2), 44: float32(math.Pi / 4),
		48: -0.3, 52: 0.1, 56: 0.2,
	} {
		binary.BigEndian.PutUint32(buf[offset:], math.Float32bits(raw))
	}
	values, err := c.RX.decode(buf, binary.BigEndian)
	if err != nil || len(values) != 16 {
		t.Fatal("decode", err, len(values))
	}
	if values["udp_infeed_entry_distancesensor_1_triggered"] != true ||
		values["udp_infeed_side_distancesensor_1_triggered"] != false {
		t.Fatal("incorrect boolean decode", values)
	}
	expected := map[string]float64{
		"udp_infeed_entry_distancesensor_1_distance_mm": 90,
		"udp_infeed_side_distancesensor_1_distance_mm":  248,
		"udp_belt_transportsurface_parallel_speed_mm_s": -250,
		"udp_sprocket_motor_hingejoint_1_speed_deg_s":   900,
		"udp_blade_joint_speed_deg_s":                   -900,
		"udp_roller_drive_hingejoint_1_speed_deg_s":     720,
		"udp_roller_idle_hingejoint_1_speed_deg_s":      720,
		"udp_sprocket_motor_hingejoint_1_angle_deg":     180,
		"udp_blade_joint_angle_deg":                     -180,
		"udp_roller_drive_hingejoint_1_angle_deg":       90,
		"udp_roller_idle_hingejoint_1_angle_deg":        45,
		"udp_test_block_com_x_mm":                       -300,
		"udp_test_block_com_y_mm":                       100,
		"udp_test_block_com_z_mm":                       200,
	}
	for name, want := range expected {
		got, ok := values[name].(float64)
		if !ok || math.Abs(got-want) > 0.001 {
			t.Fatalf("%s: got %v want %v", name, values[name], want)
		}
	}
	defs := c.RX.definitions
	if defs[0].Source != "digital_input_equivalent" || defs[2].Source != "mcd_simulation" ||
		defs[0].Category != "数字输入对应（仿真）" || defs[2].Category != "MCD 仿真反馈" {
		t.Fatal("source classification missing")
	}
	for _, n := range []int{2, 59, 1084} {
		if _, err := c.RX.decode(make([]byte, n), binary.BigEndian); err == nil {
			t.Fatalf("accepted %d-byte packet", n)
		}
	}
}
