package tui

import (
	"io/fs"
	"testing"
)

// TestRefusedFileMode: only folders, pipes, sockets and devices are refused.
// Windows reports ModeIrregular for files with some reparse tags, such as
// compact /exe (WOF) files; those are ordinary files and must upload.
func TestRefusedFileMode(t *testing.T) {
	for _, tt := range []struct {
		name string
		mode fs.FileMode
		want bool
	}{
		{"regular", 0o644, false},
		{"irregular", fs.ModeIrregular | 0o644, false},
		{"directory", fs.ModeDir | 0o755, true},
		{"named pipe", fs.ModeNamedPipe | 0o600, true},
		{"socket", fs.ModeSocket | 0o600, true},
		{"block device", fs.ModeDevice | 0o600, true},
		{"char device", fs.ModeDevice | fs.ModeCharDevice | 0o600, true},
	} {
		if got := refusedFileMode(tt.mode); got != tt.want {
			t.Errorf("%s: refusedFileMode(%v) = %v, want %v", tt.name, tt.mode, got, tt.want)
		}
	}
}
