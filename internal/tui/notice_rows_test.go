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
			a.users.items = nil
			for i := range 40 {
				a.users.items = append(a.users.items, userItem{name: fmt.Sprintf("user-%02d", i), keyCountKnown: true})
			}
			step(a, key("end"))
			a.users.errs.set(errUserAction, denied)
			return "user-39"
		}},
		{"bucket access", func(a *App) string {
			userAccessScene(a)
			a.users.detailAccess = nil
			for i := range 40 {
				a.users.detailAccess = append(a.users.detailAccess, model.BucketAccess{Bucket: fmt.Sprintf("bucket-%02d", i), Permission: model.PermRead})
			}
			step(a, key("end"))
			a.users.errs.set(errUserDetail, denied)
			return "bucket-39"
		}},
		{"access keys", func(a *App) string {
			setupUserKeys(a)
			keys := a.users.keys
			a.users.keys = nil
			for i := range 40 {
				k := keys[i%2]
				k.AccessKeyID = fmt.Sprintf("EXAMPLEKEYID%04d", i)
				a.users.keys = append(a.users.keys, k)
			}
			step(a, key("end"))
			a.users.errs.set(errUserDetail, denied)
			return "EXAMPLEKEYID0039"
		}},
		{"access tab", func(a *App) string {
			accessReadableScene(a)
			a.buckets.bucketUsers = nil
			for i := range 40 {
				a.buckets.bucketUsers = append(a.buckets.bucketUsers, bucketUserItem{fmt.Sprintf("user-%02d", i), model.PermRead})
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
