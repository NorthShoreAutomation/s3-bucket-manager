package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func writeRecentFile(t *testing.T, config string, data []byte) string {
	t.Helper()
	dir := filepath.Join(config, "s3m")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "recent.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// loadWithin fails the test if loadRecent blocks.
func loadWithin(t *testing.T, account, profile string) []recentBucket {
	t.Helper()
	done := make(chan []recentBucket, 1)
	go func() { done <- loadRecent(account, profile) }()
	select {
	case got := <-done:
		return got
	case <-time.After(3 * time.Second):
		t.Fatal("loadRecent blocked")
		return nil
	}
}

func TestRecentStoreIgnoresOversizeFile(t *testing.T) {
	config, _ := isolateConfig(t)
	list := `[{"name":"alpha"}]`
	big := `{"version":1,"profiles":{"111122223333/work":` + list + `},"pad":"` + strings.Repeat("x", 10<<20) + `"}`
	writeRecentFile(t, config, []byte(big))
	if got := loadWithin(t, "111122223333", "work"); len(got) != 0 {
		t.Fatalf("oversize file was read: %v", got)
	}
}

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

func TestRecentStoreIgnoresSymlink(t *testing.T) {
	config, home := isolateConfig(t)
	target := filepath.Join(home, "elsewhere.json")
	if err := os.WriteFile(target, []byte(`{"version":1,"profiles":{"111122223333/work":[{"name":"alpha"}]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(config, "s3m")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "recent.json")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	if got := loadWithin(t, "111122223333", "work"); len(got) != 0 {
		t.Fatalf("symlink was followed: %v", got)
	}
}

func TestRecentStoreCapsAndValidatesEntries(t *testing.T) {
	config, _ := isolateConfig(t)
	list := make([]recentBucket, 0, 10000)
	list = append(list,
		recentBucket{Name: "esc\x1b[31m", Region: "us-east-1"},
		recentBucket{Name: "good-region", Region: "us-east-1"},
		recentBucket{Name: "bad-region", Region: "us-east-1\x1b"},
		recentBucket{Name: "Bad_Name"},
	)
	for i := len(list); i < 10000; i++ {
		list = append(list, recentBucket{Name: fmt.Sprintf("b-%05d", i)})
	}
	data, _ := json.Marshal(recentFile{Version: 1, Profiles: map[string][]recentBucket{"111122223333/work": list}})
	writeRecentFile(t, config, data)
	if got := loadWithin(t, "111122223333", "work"); len(got) > maxRecentBuckets {
		t.Fatalf("10,000 entries gave %d", len(got))
	}
	// What fits in the size limit is capped and validated.
	data, _ = json.Marshal(recentFile{Version: 1, Profiles: map[string][]recentBucket{"111122223333/work": list[:1000]}})
	if len(data) > recentMaxBytes {
		t.Fatalf("fixture too large: %d", len(data))
	}
	writeRecentFile(t, config, data)
	got := loadWithin(t, "111122223333", "work")
	if len(got) != maxRecentBuckets {
		t.Fatalf("len = %d, want %d", len(got), maxRecentBuckets)
	}
	if got[0].Name != "good-region" || got[0].Region != "us-east-1" {
		t.Fatalf("invalid entries must be dropped, got first %+v", got[0])
	}
	for _, b := range got {
		if strings.ContainsRune(b.Name, 0x1b) || strings.ContainsRune(b.Region, 0x1b) {
			t.Fatalf("escape sequence survived: %+v", b)
		}
	}
}

func TestRecentStoreIgnoresRelativeXDG(t *testing.T) {
	_, home := isolateConfig(t)
	t.Setenv("XDG_CONFIG_HOME", "relative/config")
	if got, want := recentPath(), filepath.Join(home, ".config", "s3m", "recent.json"); got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
}

func TestRecentStoreTightensDirectory(t *testing.T) {
	config, _ := isolateConfig(t)
	dir := filepath.Join(config, "s3m")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := rememberRecent("111122223333", "work", "alpha", ""); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("directory mode = %v, %v", info.Mode().Perm(), err)
	}
}
