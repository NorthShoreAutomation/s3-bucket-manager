package tui

import (
	"os"
	"testing"
	"time"
)

// TestMain keeps every test away from the real config dir: the recent-bucket
// store writes under $XDG_CONFIG_HOME. It also pins the local time zone so
// rendered dates, and so the golden files, match on every machine.
func TestMain(m *testing.M) {
	time.Local = time.UTC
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
