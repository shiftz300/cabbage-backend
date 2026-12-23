package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultMCDPath(t *testing.T) {
	t.Chdir(t.TempDir())
	if got := defaultMCDPath(); got != "" {
		t.Fatalf("without configuration: got %q", got)
	}
	if err := os.Mkdir("mcd", 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"udp-nx12-control.json", "udp.local.json"} {
		path := filepath.Join("mcd", name)
		if err := os.WriteFile(path, []byte("{}"), 0644); err != nil {
			t.Fatal(err)
		}
		if got := defaultMCDPath(); got != path {
			t.Fatalf("got %q, want %q", got, path)
		}
	}
}
