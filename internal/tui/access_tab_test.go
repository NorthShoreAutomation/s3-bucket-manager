package tui

import (
	"testing"

	"github.com/dcorbell/s3m/internal/model"
)

// The Access cursor moves in display order (bucket, folders, users) and
// stays on the same user when the folders reload.
func TestAccessCursorKeepsItsRowWhenFoldersReload(t *testing.T) {
	m := filesModel("a.txt")
	goToTab(&m, tabAccess)
	m.open.prefixes = []prefixItem{{prefix: "clients/"}}
	m.open.users = []bucketUserItem{{"alice", model.PermRead}, {"bob", model.PermRead}}
	for _, want := range []accessSection{sectionPrefixes, sectionUsers, sectionUsers} {
		m, _ = m.update(key("down"))
		if got := m.cursorSection(); got != want {
			t.Fatalf("down went to %s, want %s", got, want)
		}
	}
	m.open.setPrefixes([]prefixItem{{prefix: "clients/"}, {prefix: "public/"}, {prefix: "renders/"}})
	if m.cursorSection() != sectionUsers || m.open.users[m.userIndex()].username != "bob" {
		t.Fatalf("folder reload moved the cursor off bob: %d", m.open.accessCursor)
	}
	m.open.setPrefixes(nil)
	if m.cursorSection() != sectionUsers || m.open.users[m.userIndex()].username != "bob" {
		t.Fatalf("empty folder reload moved the cursor off bob: %d", m.open.accessCursor)
	}
}
