package mcd

import (
	"fmt"
	"math"
	"os"
	"strings"

	"github.com/shiftz300/cabbage-backend/internal/store"
)

// NX exports offsets, types and conversion factors for the actual assembly.
// Network settings remain in the adapter configuration.
type mcdManifest struct {
	Protocol      string               `json:"protocol"`
	Connection    string               `json:"connection"`
	PacketBytes   int                  `json:"packet_bytes"`
	RemoteIP      string               `json:"remote_ip"`
	RemotePort    int                  `json:"remote_port"`
	LocalIP       string               `json:"local_ip"`
	LocalPort     int                  `json:"local_port"`
	UpdateSeconds float64              `json:"update_seconds"`
	Channels      []mcdManifestChannel `json:"channels"`
	WireByteOrder string               `json:"wire_byte_order"`
}

type mcdManifestChannel struct {
	Name       string  `json:"name"`
	Object     string  `json:"object"`
	PropertyID int     `json:"property_id"`
	Type       string  `json:"type"`
	Offset     int     `json:"offset"`
	Unit       string  `json:"unit"`
	WireUnit   string  `json:"wire_unit"`
	Scale      float64 `json:"wire_to_named_unit"`
	Source     string  `json:"source,omitempty"`
}

type SignalDefinition struct {
	Signal     string  `json:"signal"`
	Label      string  `json:"label"`
	Category   string  `json:"category"`
	Object     string  `json:"object,omitempty"`
	PropertyID int     `json:"property_id,omitempty"`
	Type       string  `json:"type"`
	Offset     int     `json:"offset"`
	Bit        int     `json:"bit,omitempty"`
	Unit       string  `json:"unit,omitempty"`
	WireUnit   string  `json:"wire_unit,omitempty"`
	Scale      float64 `json:"wire_to_named_unit"`
	Source     string  `json:"source,omitempty"`
}

func loadMCDManifest(path string) (mcdLayout, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return mcdLayout{}, "", err
	}
	defer f.Close()
	var manifest mcdManifest
	if err := store.DecodeJSON(f, &manifest); err != nil {
		return mcdLayout{}, "", err
	}
	if manifest.WireByteOrder != "big" && manifest.WireByteOrder != "little" {
		return mcdLayout{}, "", fmt.Errorf("invalid manifest byte order")
	}
	layout := mcdLayout{
		Bytes: manifest.PacketBytes, scales: make(map[string]float64),
		definitions: make([]SignalDefinition, 0, len(manifest.Channels)),
	}
	for _, ch := range manifest.Channels {
		var fieldType string
		switch ch.Type {
		case "bool_bit0":
			fieldType = "BOOL"
		case "float32":
			fieldType = "REAL"
		default:
			return mcdLayout{}, "", fmt.Errorf("unsupported manifest field %s: %s", ch.Name, ch.Type)
		}
		if ch.Scale == 0 || math.IsNaN(ch.Scale) || math.IsInf(ch.Scale, 0) {
			return mcdLayout{}, "", fmt.Errorf("invalid conversion factor for %s", ch.Name)
		}
		layout.Fields = append(layout.Fields, mcdField{Signal: ch.Name, Type: fieldType, Offset: ch.Offset})
		layout.scales[ch.Name] = ch.Scale
		label, category, unit := describeMCDChannel(ch)
		if ch.Source == "digital_input_equivalent" {
			category = "数字输入对应（仿真）"
		} else if ch.Source == "mcd_simulation" {
			category = "MCD 仿真反馈"
		}
		layout.definitions = append(layout.definitions, SignalDefinition{
			Signal: ch.Name, Label: label, Category: category,
			Object: ch.Object, PropertyID: ch.PropertyID, Type: fieldType,
			Offset: ch.Offset, Unit: unit, WireUnit: ch.WireUnit, Scale: ch.Scale, Source: ch.Source,
		})
	}
	if err := layout.validate(); err != nil {
		return mcdLayout{}, "", err
	}
	return layout, manifest.WireByteOrder, nil
}

func describeMCDChannel(ch mcdManifestChannel) (label, category, unit string) {
	objectNames := map[string]string{
		"infeed_entry_DistanceSensor(1)": "入口红外", "infeed_side_DistanceSensor(1)": "侧向红外",
		"belt_TransportSurface": "输送带", "Blade_Joint": "刀盘转动副",
		"roller_drive_HingeJoint(1)": "链传动滚轮 1", "roller_idle_HingeJoint(1)": "链传动滚轮 2",
		"sprocket_motor_HingeJoint(1)": "送料电机", "Blade_Rigid": "刀盘刚体",
		"roller_drive": "链传动滚轮 1 刚体", "roller_idle": "链传动滚轮 2 刚体",
		"sprocket_motor": "送料电机刚体", "test_block": "测试物料",
	}
	object := objectNames[ch.Object]
	category = "机构状态"
	if object == "" {
		switch {
		case strings.HasPrefix(ch.Object, "chain_HingeJoint("):
			object = "链节 " + strings.TrimSuffix(strings.TrimPrefix(ch.Object, "chain_HingeJoint("), ")")
			category = "链节转动"
		case strings.HasPrefix(ch.Object, "chain_link("):
			object = "链节 " + strings.TrimSuffix(strings.TrimPrefix(ch.Object, "chain_link("), ")")
			category = "链节位置"
		case strings.HasPrefix(ch.Object, "belt_Cleat("):
			object = "挡条 " + strings.TrimSuffix(strings.TrimPrefix(ch.Object, "belt_Cleat("), ")")
			category = "挡条位置"
		default:
			object = ch.Object
		}
	}
	switch ch.Unit {
	case "MilliMeter":
		unit = "mm"
	case "MilliMeterPerSecond":
		unit = "mm/s"
	case "Degrees":
		unit = "°"
	case "DegreesPerSecond":
		unit = "°/s"
	default:
		unit = ch.Unit
	}
	var property string
	switch ch.PropertyID {
	case 2000:
		property = "触发"
		unit = "bool"
	case 3000:
		property = "距离"
	case 5000:
		property = "角度"
	case 9000:
		property = "角速度"
	case 1000:
		if unit == "mm/s" {
			property = "表面速度"
		} else {
			property = "质心 X"
		}
	case 1010:
		property = "质心 Y"
	case 1020:
		property = "质心 Z"
	default:
		return ch.Name, category, unit
	}
	return object + " · " + property, category, unit
}

func (a *Adapter) Signals() []SignalDefinition {
	if a == nil {
		return []SignalDefinition{}
	}
	if a.config.RX.definitions != nil {
		return a.config.RX.definitions
	}
	defs := make([]SignalDefinition, 0, len(a.config.RX.Fields))
	for _, field := range a.config.RX.Fields {
		defs = append(defs, SignalDefinition{
			Signal: field.Signal, Label: field.Signal, Category: "MCD",
			Type: field.Type, Offset: field.Offset, Bit: field.Bit, Scale: 1,
		})
	}
	return defs
}
