//go:build !windows

package tui

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestRecentStoreIgnoresFIFO(t *testing.T) {
	config, _ := isolateConfig(t)
	dir := filepath.Join(config, "s3m")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "recent.json"), 0o600); err != nil {
		t.Skip("mkfifo unavailable:", err)
	}
	if got := loadWithin(t, "111122223333", "work"); len(got) != 0 {
		t.Fatalf("fifo read as %v", got)
	}
}
