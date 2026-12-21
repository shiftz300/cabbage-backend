package demo

import _ "embed"

//go:embed parameters.csv
var Parameters []byte

//go:embed signals.csv
var Signals []byte

//go:embed cut-example.jsonl
var CutEvents []byte

//go:embed machine-example.jsonl
var MachineEvents []byte
