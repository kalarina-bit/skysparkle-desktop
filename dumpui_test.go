package main

import (
	"os"
	"testing"
)

// go test -run DumpUI -dump writes the final page for the preview.
func TestDumpUI(t *testing.T) {
	if os.Getenv("DUMP_UI") == "" {
		t.Skip()
	}
	os.WriteFile(os.Getenv("DUMP_UI"), []byte(pageHTML()), 0o644)
}
