package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/awstest"
	"github.com/dcorbell/s3m/internal/model"
)

// The Note box sits above the status line, never in its place: the line
// saying what just happened stays on screen with the note. Denial notices
// still replace the status line.

var noteSizes = [][2]int{{60, 15}, {80, 24}}

func TestUsersListShowsStatusAndNote(t *testing.T) {
	for _, size := range noteSizes {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			m := runRefreshAt(t, tooBigOnce(), size[0], size[1])
			view := m.view()
			assertOnScreen(t, view, "Refreshed s3m policies")
			assertOnScreen(t, view, "Note")
			assertFixtureBounds(t, view, size[0], size[1])
		})
	}
}

func TestUsersListShowsARefreshErrorWithTheNote(t *testing.T) {
	for _, size := range noteSizes {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			tries := map[string]int{}
			fake := &fakeIAM{users: []string{"alice", "bob"}, policy: rwPolicy, putUser: func(user string) error {
				tries[user]++
				switch {
				case user == "bob":
					return awstest.APIErr("IAM", "PutUserPolicy", "Throttling", "Rate exceeded")
				case tries[user] == 1:
					return awstest.APIErr("IAM", "PutUserPolicy", "LimitExceeded", "Maximum policy size exceeded")
				}
				return nil
			}}
			view := runRefreshAt(t, fake, size[0], size[1]).view()
			assertOnScreen(t, view, "refresh skipped 1")
			assertOnScreen(t, view, "Note")
		})
	}
}

func TestUserAccessShowsStatusAndNote(t *testing.T) {
	for _, size := range noteSizes {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			m := newUsersModel(&awsClient.Client{IAM: tooBigOnce()})
			m.width, m.height = size[0], size[1]
			setUsersMode(&m, usersDetailReview)
			m.detail.user = "demo-uploader"
			m.detail.known = true
			m.detail.items = []model.BucketAccess{{Bucket: "files", Permission: model.PermRead}}
			editUsersDraft(&m, func(d *usersDraft) {
				d.action, d.bucket, d.old, d.permission = editChange, "files", model.PermRead, model.PermReadWrite
				d.access = []model.BucketAccess{{Bucket: "files", Permission: model.PermReadWrite}}
			})
			m.confirmField.input.SetValue("yes")
			m, cmd := m.update(key("enter"))
			m, _ = m.update(cmd())
			view := m.view()
			assertOnScreen(t, view, "Permissions updated.")
			assertOnScreen(t, view, "Note")
		})
	}
}

func TestAccessTabShowsStatusAndNote(t *testing.T) {
	for _, size := range noteSizes {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			a := layoutApp(size[0], size[1])
			a.buckets.client.IAM = tooBigOnce()
			assignScene(&a)
			step(&a, key("j"))
			step(&a, key("enter"))
			step(&a, key("1"))
			runApp(&a, step(&a, key("enter")))
			view := a.View()
			assertOnScreen(t, view, "Applied")
			assertOnScreen(t, view, "Note")
		})
	}
}

// A later message on the Access tab replaces the grant's note with it:
// the note never outlives the line it came with.
func TestAccessNoteClearsWithTheNextMessage(t *testing.T) {
	a := layoutApp(100, 30)
	a.buckets.client.IAM = tooBigOnce()
	assignScene(&a)
	step(&a, key("j"))
	step(&a, key("enter"))
	step(&a, key("1"))
	runApp(&a, step(&a, key("enter")))
	assertOnScreen(t, a.View(), "Note")
	_, id := a.buckets.mutation.start()
	step(&a, operationDoneMsg{message: "Made clients/ public", task: id})
	view := a.View()
	assertOnScreen(t, view, "Made clients/ public")
	if a.buckets.accessNote != "" {
		t.Fatalf("stale note kept: %q", a.buckets.accessNote)
	}
	for _, line := range []string{"Note", "Self-read left out"} {
		if containsLine(view, line) {
			t.Fatalf("stale %q on screen:\n%s", line, view)
		}
	}
}

func containsLine(view, want string) bool {
	return strings.Contains(ansi.Strip(view), want)
}
