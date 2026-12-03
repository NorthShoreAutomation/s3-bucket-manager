package tui

import (
	"strings"
	"testing"
	"time"
)

const clipboardNote = "Clipboard managers may keep a history."

func TestCopiedSecretWarnsAboutClipboardHistory(t *testing.T) {
	a := screenFixture(120, 40)
	a.screen = screenUsers
	setUsersMode(&a.users, usersShowCreds)
	a.users.creds.copyText = func(string) error { return nil }
	step(&a, key("c"))
	if !strings.Contains(a.users.creds.message, "Copied. "+clipboardNote) {
		t.Fatalf("message = %q", a.users.creds.message)
	}
}

func TestCopiedLinkWarnsAboutClipboardHistory(t *testing.T) {
	m, _ := newTestShare(time.Time{})
	m.result.URL = "https://example.com/x"
	m.result.ExpiresAt = time.Now().Add(time.Hour)
	m.copyText = func(string) error { return nil }
	m.copyLink()
	if !strings.Contains(m.copyStatus, "Copied. "+clipboardNote) {
		t.Fatalf("copyStatus = %q", m.copyStatus)
	}
}
