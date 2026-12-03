package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/dcorbell/s3m/internal/awstest"
	"github.com/dcorbell/s3m/internal/model"
)

// cursorRow is the line of view that carries the cursor marker, or "".
func cursorLineOf(view string) string {
	for _, line := range strings.Split(ansi.Strip(view), "\n") {
		if strings.Contains(line, "▸ ") {
			return line
		}
	}
	return ""
}

// A permission notice pinned above the bottom border takes rows from the
// list, so the cursor row on the last line of a long list must still show:
// the list scrolls to keep it above the notice.
func TestCursorStaysAboveAPinnedNotice(t *testing.T) {
	denied := awstest.Denied("IAM", "AttachUserPolicy", "iam:PutUserPolicy")
	cases := []struct {
		name  string
		setup func(a *App) string // returns the label on the cursor row
	}{
		{"users", func(a *App) string {
			usersListScene(a)
			a.users.list.items = nil
			for i := range 40 {
				a.users.list.items = append(a.users.list.items, userItem{name: fmt.Sprintf("user-%02d", i), keyCountKnown: true})
			}
			step(a, key("end"))
			a.users.errs.set(errUserAction, denied)
			return "user-39"
		}},
		{"bucket access", func(a *App) string {
			userAccessScene(a)
			a.users.detail.items = nil
			for i := range 40 {
				a.users.detail.items = append(a.users.detail.items, model.BucketAccess{Bucket: fmt.Sprintf("bucket-%02d", i), Permission: model.PermRead})
			}
			step(a, key("end"))
			a.users.errs.set(errUserDetail, denied)
			return "bucket-39"
		}},
		{"access keys", func(a *App) string {
			setupUserKeys(a)
			keys := a.users.keys.items
			a.users.keys.items = nil
			for i := range 40 {
				k := keys[i%2]
				k.AccessKeyID = fmt.Sprintf("EXAMPLEKEYID%04d", i)
				a.users.keys.items = append(a.users.keys.items, k)
			}
			step(a, key("end"))
			a.users.errs.set(errUserDetail, denied)
			return "EXAMPLEKEYID0039"
		}},
		{"access tab", func(a *App) string {
			accessReadableScene(a)
			a.buckets.open.users = nil
			for i := range 40 {
				a.buckets.open.users = append(a.buckets.open.users, bucketUserItem{fmt.Sprintf("user-%02d", i), model.PermRead})
			}
			step(a, key("end"))
			a.buckets.errs.set(errAccess, denied)
			return "user-39"
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := layoutApp(100, 30)
			want := c.setup(&a)
			view := a.View()
			if !strings.Contains(ansi.Strip(view), noticeTitle) {
				t.Fatalf("no notice pinned:\n%s", ansi.Strip(view))
			}
			if line := cursorLineOf(view); !strings.Contains(line, want) {
				t.Fatalf("cursor row %q is not shown above the notice (cursor line %q):\n%s", want, line, ansi.Strip(view))
			}
		})
	}
}

// With no body row left under the Access head, the panel still starts its
// body at the cursor row rather than past it.
func TestAccessKeepsTheCursorRowWhenNoBodyRowIsLeft(t *testing.T) {
	for _, height := range []int{1, 2, 3, 4} {
		a := layoutApp(60, 30)
		accessReadableScene(&a)
		for range 3 { // past the bucket and both folders to the first user
			step(&a, key("j"))
		}
		a.buckets.height = height
		p := a.buckets.accessPanel(60)
		if line := cursorLineOf(strings.Join(p.lines, "\n")); line == "" {
			t.Errorf("height %d: the cursor row is not in the body:\n%s", height, ansi.Strip(strings.Join(p.lines, "\n")))
		}
	}
}
