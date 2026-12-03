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
