package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// guardUsers is a users model sized to draw, with alice and bob listed.
func guardUsers() usersModel {
	m := newUsersModel(&awsClient.Client{})
	m.width, m.height = 100, 30
	m.list.loading = false
	m.list.items = []userItem{{name: "alice"}, {name: "bob"}}
	return m
}

// The New user wizard's bucket step waits only for its own bucket list,
// not for an open user's access.
func TestWizardBucketStepIgnoresDetailLoading(t *testing.T) {
	m := guardUsers()
	setUsersMode(&m, usersCreateBuckets)
	setPickerBuckets(&m, bucketItem{name: "example-bucket"})
	m.detail.loading = true
	view := ansi.Strip(m.view())
	if strings.Contains(view, "Loading buckets") || !strings.Contains(view, "example-bucket") {
		t.Fatalf("wizard waited on the detail's access:\n%s", view)
	}
}

// a on alice, Esc before her access loads, then bob's keys, Esc and r:
// bob's access loading does not open Add bucket access.
func TestAddAccessRequestDoesNotOutliveItsUser(t *testing.T) {
	m := guardUsers()
	m, _ = m.update(key("a"))
	for _, k := range []string{"esc", "down", "K", "esc", "r"} {
		m, _ = m.update(key(k))
	}
	if m.detail.user != "bob" || usersModeOf(m) != usersDetail {
		t.Fatalf("not on bob's access: user %q mode %v", m.detail.user, usersModeOf(m))
	}
	m, _ = m.update(usersResultMsg{id: uint64(m.detail.load), kind: resultAccess, username: "bob"})
	if m.popup != nil {
		t.Fatalf("bob's access opened %T unasked", m.popup)
	}
}
