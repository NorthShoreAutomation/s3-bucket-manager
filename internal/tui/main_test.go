package tui

import (
	"os"
	"testing"
)

// TestMain keeps every test away from the real config dir: the recent-bucket
// store writes under $XDG_CONFIG_HOME.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "s3m-tui-config-")
	if err != nil {
		panic(err)
	}
	os.Setenv("XDG_CONFIG_HOME", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
