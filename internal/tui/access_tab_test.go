package tui

import (
	"testing"

	awsClient "github.com/dcorbell/s3m/internal/aws"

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

// Remove access removes the user the dialog named, and the users with
// access afterwards are the current ones: a reload that landed while the
// dialog was open is kept.
func TestRemoveUserRemovesTheNamedUserFromTheCurrentList(t *testing.T) {
	m := filesModel("a.txt")
	m.client = &awsClient.Client{IAM: &fakeIAM{}}
	goToTab(&m, tabAccess)
	m.open.users = []bucketUserItem{{"alice", model.PermRead}, {"bob", model.PermRead}}
	m.open.accessCursor = 2 // bob
	m, _ = m.update(key("x"))
	if m.mode != bucketDetailConfirmRemoveUser {
		t.Fatalf("x did not open the confirmation: %v", m.mode)
	}
	// A reload lands while the dialog is open.
	m, _ = m.update(bucketUsersLoadedMsg{bucket: "bucket-a", request: m.open.usersLoad.next(), users: []model.UserPermission{
		{Username: "alice", Permission: model.PermRead}, {Username: "bob", Permission: model.PermRead}, {Username: "demo-uploader", Permission: model.PermReadWrite}}})
	m.confirm.field.input.SetValue("yes")
	m, cmd := m.update(key("enter"))
	if cmd == nil {
		t.Fatal("yes did not start the removal")
	}
	msg, ok := cmd().(bucketAccessUpdatedMsg)
	if !ok || msg.removed != "bob" {
		t.Fatalf("removal result %#v, want bob removed", msg)
	}
	m, _ = m.update(msg)
	var names []string
	for _, u := range m.open.users {
		names = append(names, u.username)
	}
	if len(names) != 2 || names[0] != "alice" || names[1] != "demo-uploader" {
		t.Fatalf("users after removal: %v", names)
	}
}
