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
	if err := os.Setenv("XDG_CONFIG_HOME", dir); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
