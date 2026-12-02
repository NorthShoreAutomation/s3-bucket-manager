package secretfile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSaveCredentialsCreatesPrivateFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "creds.json")
	if err := SaveCredentials(path, "alice", "AKIA1", "secret"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", info.Mode().Perm())
	}
	var got map[string]string
	raw, _ := os.ReadFile(path)
	if json.Unmarshal(raw, &got) != nil || got["secret_access_key"] != "secret" || got["access_key_id"] != "AKIA1" || got["username"] != "alice" {
		t.Fatalf("content: %s", raw)
	}
}

func TestSaveCredentialsNeverOverwrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "creds.json")
	if err := os.WriteFile(path, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SaveCredentials(path, "alice", "AKIA1", "secret"); err == nil {
		t.Fatal("an existing file was overwritten")
	}
	raw, _ := os.ReadFile(path)
	info, _ := os.Stat(path)
	if string(raw) != "keep" || info.Mode().Perm() != 0o644 {
		t.Fatalf("existing file changed: %q %v", raw, info.Mode().Perm())
	}
}

func TestSaveCredentialsDoesNotFollowSymlinks(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	link := filepath.Join(dir, "creds.json")
	if err := os.Symlink(target, link); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	if err := SaveCredentials(link, "alice", "AKIA1", "secret"); err == nil {
		t.Fatal("wrote through a symlink")
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatal("symlink target was created")
	}
}

func TestCredentialPathIsSafeAndInHome(t *testing.T) {
	t.Setenv("HOME", "/home/test")
	path, err := CredentialPath("../alice", "AKIA/1")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(path) != "/home/test" || strings.Contains(filepath.Base(path), "/") || !strings.HasSuffix(path, "-credentials.json") {
		t.Fatalf("path = %q", path)
	}
}

func TestCredentialPathFailsWithoutHome(t *testing.T) {
	t.Setenv("HOME", "")
	if _, err := CredentialPath("alice", "AKIA1"); err == nil {
		t.Fatal("expected an error when the home directory is unknown")
	}
}
