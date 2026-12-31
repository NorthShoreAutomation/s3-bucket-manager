package tui

import (
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// The recent-bucket store remembers buckets opened with a profile, so keys
// without s3:ListAllMyBuckets still see their buckets. It holds bucket names
// and regions, keyed by AWS account ID and profile name, so the file also
// reveals the account IDs used. It never holds keys or credentials.
//
// The file is untrusted input: only a regular file of at most recentMaxBytes
// is read, and entries that are not valid bucket names and regions are dropped.

const maxRecentBuckets = 20

// recentMaxBytes bounds how much of recent.json is read. A larger file is
// treated as corrupt and gives no entries.
const recentMaxBytes = 64 << 10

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

func recentPath() string { return configPath("recent.json") }

// configPath uses $XDG_CONFIG_HOME/s3m or ~/.config/s3m. Ignore relative
// values of XDG_CONFIG_HOME and skip persistence if neither is available.
func configPath(name string) string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(dir) {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return ""
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "s3m", name)
}

func recentKey(account, profile string) string {
	if profile == "" {
		profile = "default"
	}
	return account + "/" + profile
}

func readRecentFile(path string) recentFile {
	file := recentFile{Version: 1, Profiles: map[string][]recentBucket{}}
	raw, ok := readRegularFile(path, recentMaxBytes)
	if !ok {
		return file
	}
	var parsed recentFile
	if json.Unmarshal(raw, &parsed) != nil || parsed.Profiles == nil {
		return file
	}
	for key, list := range parsed.Profiles {
		if clean := cleanRecent(list); len(clean) > 0 {
			file.Profiles[key] = clean
		}
	}
	return file
}

// lstatFile is os.Lstat; tests replace it to swap the file after the check.
var lstatFile = os.Lstat

// readRegularFile reads path only if it is a file (not a symlink, folder,
// FIFO, socket or device) of at most limit bytes.
func readRegularFile(path string, limit int64) ([]byte, bool) {
	before, err := lstatFile(path)
	if err != nil || before.Mode().Type()&fs.ModeSymlink != 0 || refusedFileMode(before.Mode()) || before.Size() > limit {
		return nil, false
	}
	// The open does not block and checks the type on the open handle, so a
	// FIFO or device swapped in after the Lstat can't stall startup.
	f, after, err := openRegularFile(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	if !os.SameFile(before, after) {
		return nil, false
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return nil, false
	}
	return raw, true
}

// cleanRecent keeps the first maxRecentBuckets entries with a valid bucket
// name and an empty or valid region, without duplicates.
func cleanRecent(list []recentBucket) []recentBucket {
	clean := make([]recentBucket, 0, min(len(list), maxRecentBuckets))
	seen := map[string]bool{}
	for _, b := range list {
		if len(clean) == maxRecentBuckets {
			break
		}
		if !awsClient.ValidBucketName(b.Name) || (b.Region != "" && !awsClient.ValidRegion(b.Region)) || seen[b.Name] {
			continue
		}
		seen[b.Name] = true
		clean = append(clean, b)
	}
	return clean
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
// An invalid bucket name or region is not remembered.
func rememberRecent(account, profile, bucket, region string) error {
	if !awsClient.ValidBucketName(bucket) || (region != "" && !awsClient.ValidRegion(region)) {
		return nil
	}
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
	return writeConfigFile(path, raw)
}

// Replace private settings atomically. Never write through an existing link.
func writeConfigFile(path string, raw []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// The directory may predate s3m or have been created with a wider umask.
	if info, err := os.Lstat(dir); err == nil && info.IsDir() && info.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return err
		}
	}
	tmp, err := os.CreateTemp(dir, ".s3m-*")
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
