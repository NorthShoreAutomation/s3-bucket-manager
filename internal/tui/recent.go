package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// The recent-bucket store remembers buckets opened with a profile, so keys
// without s3:ListAllMyBuckets still see their buckets. It holds bucket names
// and regions only, never keys or credentials.

const maxRecentBuckets = 20

type recentBucket struct {
	Name   string `json:"name"`
	Region string `json:"region,omitempty"`
}

type recentFile struct {
	Version  int                       `json:"version"`
	Profiles map[string][]recentBucket `json:"profiles"`
}

// recentMu serialises read-modify-write cycles from concurrent commands.
var recentMu sync.Mutex

// recentPath is $XDG_CONFIG_HOME/s3m/recent.json, falling back to
// ~/.config/s3m/recent.json. It is empty when neither can be found.
func recentPath() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return ""
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "s3m", "recent.json")
}

func recentKey(account, profile string) string {
	if profile == "" {
		profile = "default"
	}
	return account + "/" + profile
}

func readRecentFile(path string) recentFile {
	file := recentFile{Version: 1, Profiles: map[string][]recentBucket{}}
	raw, err := os.ReadFile(path)
	if err != nil {
		return file
	}
	var parsed recentFile
	if json.Unmarshal(raw, &parsed) != nil || parsed.Profiles == nil {
		return file
	}
	parsed.Version = 1
	return parsed
}

// loadRecent returns the remembered buckets for account and profile, most
// recent first. An unknown account, a missing file or a bad file give none.
func loadRecent(account, profile string) []recentBucket {
	path := recentPath()
	if account == "" || path == "" {
		return nil
	}
	recentMu.Lock()
	defer recentMu.Unlock()
	return readRecentFile(path).Profiles[recentKey(account, profile)]
}

// rememberRecent moves bucket to the front of the list, keeping 20 entries.
func rememberRecent(account, profile, bucket, region string) error {
	return updateRecent(account, profile, func(list []recentBucket) []recentBucket {
		return pushRecent(list, recentBucket{Name: bucket, Region: region})
	})
}

// forgetRecent removes bucket from the list.
func forgetRecent(account, profile, bucket string) error {
	return updateRecent(account, profile, func(list []recentBucket) []recentBucket {
		return dropRecent(list, bucket)
	})
}

// pushRecent returns list with b first and at most 20 entries. It keeps a
// known region when b has none.
func pushRecent(list []recentBucket, b recentBucket) []recentBucket {
	next := []recentBucket{b}
	for _, existing := range list {
		if existing.Name == b.Name {
			if next[0].Region == "" {
				next[0].Region = existing.Region
			}
			continue
		}
		next = append(next, existing)
	}
	if len(next) > maxRecentBuckets {
		next = next[:maxRecentBuckets]
	}
	return next
}

func dropRecent(list []recentBucket, bucket string) []recentBucket {
	next := make([]recentBucket, 0, len(list))
	for _, existing := range list {
		if existing.Name != bucket {
			next = append(next, existing)
		}
	}
	return next
}

func updateRecent(account, profile string, change func([]recentBucket) []recentBucket) error {
	path := recentPath()
	if account == "" || path == "" {
		return nil
	}
	recentMu.Lock()
	defer recentMu.Unlock()
	file := readRecentFile(path)
	key := recentKey(account, profile)
	file.Profiles[key] = change(file.Profiles[key])
	if len(file.Profiles[key]) == 0 {
		delete(file.Profiles, key)
	}
	raw, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".recent-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
