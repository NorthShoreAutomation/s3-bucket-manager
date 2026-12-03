//go:build !windows

package tui

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// TestFilePickerRefusesSpecialFiles: opening a FIFO for upload blocks, so a
// FIFO, or a link to one, is listed but can't be selected.
func TestFilePickerRefusesSpecialFiles(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600); err != nil {
		t.Skip("mkfifo unavailable:", err)
	}
	if err := os.Symlink("pipe", filepath.Join(dir, "pipelink")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fp := filePickerModel{path: dir, height: 20}.loadDir()
	for i, item := range fp.items {
		fp.cursor = i
		_, _, selected := fp.update(key("enter"))
		switch item.name {
		case "pipe", "pipelink":
			if !item.special || item.isDir {
				t.Errorf("%s: %+v, want special", item.name, item)
			}
			if selected != "" {
				t.Errorf("selected %q", selected)
			}
		case "file.txt":
			if item.special || selected != filepath.Join(dir, "file.txt") {
				t.Errorf("regular file: %+v selected %q", item, selected)
			}
		}
	}
	if len(fp.items) != 3 {
		t.Fatalf("items = %v, want all three listed", fp.items)
	}
	marked := false
	for _, line := range fp.lines(60) {
		marked = marked || (strings.Contains(line, "pipe ") && strings.Contains(line, "Special"))
	}
	if !marked {
		t.Fatal("FIFO not marked as special")
	}
}
