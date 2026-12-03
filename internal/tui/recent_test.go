package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// isolateConfig points the XDG config dir and HOME at fresh temp dirs and
// returns the config dir. Nothing may be written outside it.
func isolateConfig(t *testing.T) (config, home string) {
	t.Helper()
	config, home = t.TempDir(), t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("HOME", home)
	return config, home
}

func assertEmptyDir(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("%s should be empty, has %v", dir, entries)
	}
}

func TestRecentStorePathFollowsXDG(t *testing.T) {
	config, home := isolateConfig(t)
	if got, want := recentPath(), filepath.Join(config, "s3m", "recent.json"); got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	if got, want := recentPath(), filepath.Join(home, ".config", "s3m", "recent.json"); got != want {
		t.Fatalf("fallback path = %q, want %q", got, want)
	}
}

func TestRecentStoreRemembersPerAccountAndProfile(t *testing.T) {
	config, home := isolateConfig(t)
	if err := rememberRecent("111122223333", "work", "alpha", "us-west-2"); err != nil {
		t.Fatal(err)
	}
	if err := rememberRecent("111122223333", "work", "beta", "eu-west-1"); err != nil {
		t.Fatal(err)
	}
	if err := rememberRecent("111122223333", "work", "alpha", "us-west-2"); err != nil {
		t.Fatal(err)
	}
	if err := rememberRecent("111122223333", "other", "gamma", ""); err != nil {
		t.Fatal(err)
	}
	if err := rememberRecent("444455556666", "work", "delta", ""); err != nil {
		t.Fatal(err)
	}
	got := loadRecent("111122223333", "work")
	if fmt.Sprint(got) != fmt.Sprint([]recentBucket{{"alpha", "us-west-2"}, {"beta", "eu-west-1"}}) {
		t.Fatalf("recent = %v", got)
	}
	if got := loadRecent("111122223333", "other"); len(got) != 1 || got[0].Name != "gamma" {
		t.Fatalf("other profile = %v", got)
	}
	if got := loadRecent("444455556666", "work"); len(got) != 1 || got[0].Name != "delta" {
		t.Fatalf("other account = %v", got)
	}

	path := filepath.Join(config, "s3m", "recent.json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", info.Mode().Perm())
	}
	raw, _ := os.ReadFile(path)
	for _, banned := range []string{"secret", "Secret", "AccessKey", "credential"} {
		if strings.Contains(string(raw), banned) {
			t.Fatalf("store contains %q: %s", banned, raw)
		}
	}
	entries, _ := os.ReadDir(filepath.Join(config, "s3m"))
	if len(entries) != 1 {
		t.Fatalf("temp files left behind: %v", entries)
	}
	assertEmptyDir(t, home)
}

func TestRecentStoreKeepsTwentyMostRecent(t *testing.T) {
	isolateConfig(t)
	for i := 0; i < 25; i++ {
		if err := rememberRecent("111122223333", "work", fmt.Sprintf("bucket-%02d", i), ""); err != nil {
			t.Fatal(err)
		}
	}
	got := loadRecent("111122223333", "work")
	if len(got) != 20 || got[0].Name != "bucket-24" || got[19].Name != "bucket-05" {
		t.Fatalf("recent = %v", got)
	}
}

func TestRecentStoreForgets(t *testing.T) {
	isolateConfig(t)
	_ = rememberRecent("111122223333", "work", "alpha", "")
	_ = rememberRecent("111122223333", "work", "beta", "")
	if err := forgetRecent("111122223333", "work", "alpha"); err != nil {
		t.Fatal(err)
	}
	if got := loadRecent("111122223333", "work"); len(got) != 1 || got[0].Name != "beta" {
		t.Fatalf("recent = %v", got)
	}
}

func TestRecentStoreIgnoresUnknownAccountAndBadFiles(t *testing.T) {
	config, _ := isolateConfig(t)
	if err := rememberRecent("", "work", "alpha", ""); err != nil {
		t.Fatal(err)
	}
	assertEmptyDir(t, config)
	if err := os.MkdirAll(filepath.Join(config, "s3m"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config, "s3m", "recent.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := loadRecent("111122223333", "work"); len(got) != 0 {
		t.Fatalf("corrupt file read as %v", got)
	}
	if err := rememberRecent("111122223333", "work", "alpha", ""); err != nil {
		t.Fatal(err)
	}
	if got := loadRecent("111122223333", "work"); len(got) != 1 {
		t.Fatalf("recent = %v", got)
	}
}
