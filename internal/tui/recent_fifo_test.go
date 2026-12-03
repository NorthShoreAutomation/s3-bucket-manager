//go:build !windows

package tui

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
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

// TestRecentStoreIgnoresFIFOSwappedAfterCheck: the recent file passes the
// type check, then is swapped for a FIFO before it is opened. Startup must
// not block on the open.
func TestRecentStoreIgnoresFIFOSwappedAfterCheck(t *testing.T) {
	config, _ := isolateConfig(t)
	path := writeRecentFile(t, config, []byte(`{"version":1,"profiles":{"111122223333/work":[{"name":"alpha"}]}}`))
	old := lstatFile
	t.Cleanup(func() { lstatFile = old })
	lstatFile = func(name string) (os.FileInfo, error) {
		info, err := os.Lstat(name)
		if err == nil && name == path {
			// The swap lands between the check and the open.
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := syscall.Mkfifo(path, 0o600); err != nil {
				t.Skip("mkfifo unavailable:", err)
			}
		}
		return info, err
	}
	done := make(chan []recentBucket, 1)
	go func() { done <- loadRecent("111122223333", "work") }()
	select {
	case got := <-done:
		if len(got) != 0 {
			t.Fatalf("fifo read as %v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("loadRecent blocked on a swapped-in FIFO")
	}
}
