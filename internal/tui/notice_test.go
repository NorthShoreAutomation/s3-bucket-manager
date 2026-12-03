package tui

import (
	"errors"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/dcorbell/s3m/internal/awstest"
)

func TestNoticeBoxBorderTitleAndWrapping(t *testing.T) {
	lines := []string{"Delete not permitted: these credentials lack s3:DeleteObject.", "Needs s3:DeleteObject", "The file was not deleted and is still in the bucket."}
	for _, width := range []int{60, 100, 160, 24} {
		box := strings.Join(noticeLines(noticeTitle, lines, width, ""), "\n")
		plain := strings.Split(ansi.Strip(box), "\n")
		if !strings.HasPrefix(plain[0], "╭─┤ Not permitted ├─") || !strings.HasSuffix(plain[0], "╮") {
			t.Fatalf("top border at %d: %q", width, plain[0])
		}
		if !strings.HasPrefix(plain[len(plain)-1], "╰") || !strings.HasSuffix(plain[len(plain)-1], "╯") {
			t.Fatalf("bottom border at %d: %q", width, plain[len(plain)-1])
		}
		for i, line := range plain {
			if w := ansi.StringWidth(line); w != width {
				t.Fatalf("line %d is %d wide at %d: %q", i, w, width, line)
			}
			if i > 0 && i < len(plain)-1 && (!strings.HasPrefix(line, "│ ") || !strings.HasSuffix(line, " │")) {
				t.Fatalf("line %d lacks the side borders and padding: %q", i, line)
			}
		}
		// Wrapped, never truncated: every word survives.
		text := strings.Join(strings.Fields(strings.NewReplacer("│", " ").Replace(strings.Join(plain[1:len(plain)-1], " "))), " ")
		for _, want := range lines {
			if width >= 60 && !strings.Contains(text, want) {
				t.Fatalf("at %d lost %q from %q", width, want, text)
			}
		}
		assertFixtureBounds(t, box, width, 40)
	}
}

// noticeCount is how many permission notices a view shows.
func noticeCount(view string) int { return strings.Count(ansi.Strip(view), "┤ Not permitted ├") }

func TestDenialsRenderAsNoticesAndOtherErrorsAsALine(t *testing.T) {
	denied := awstest.Denied("S3", "DeleteObject", "s3:DeleteObject")
	plainErr := errors.New("connection reset by peer")
	for _, tc := range []struct {
		name  string
		setup func(a *App, err error)
	}{
		{"files action", func(a *App, err error) { a.buckets.errs.set(errDelete, err) }},
		{"access action", func(a *App, err error) {
			a.buckets.errs.clear(errUsers)
			a.buckets.items[0].policyKnown, a.buckets.open.policyNote = true, ""
			step(a, key("tab"))
			a.buckets.errs.set(errAccess, err)
		}},
		{"bucket list action", func(a *App, err error) {
			a.screen = screenBuckets
			a.buckets.mode = bucketsList
			a.buckets.errs.set(errDeleteBucket, err)
		}},
		{"users list action", func(a *App, err error) {
			a.screen = screenUsers
			a.users.list.loading = false
			a.users.list.items = []userItem{{name: "demo-uploader"}}
			a.users.setMessageError("", err)
		}},
		{"user keys action", func(a *App, err error) {
			a.screen = screenUsers
			setUsersMode(&a.users, usersKeys)
			a.users.detail.user = "demo-uploader"
			a.users.keys.known = true
			a.users.setDetailError(err)
		}},
	} {
		a := layoutApp(100, 30)
		tc.setup(&a, denied)
		view := a.View()
		if noticeCount(view) != 1 {
			t.Fatalf("%s: want one notice:\n%s", tc.name, ansi.Strip(view))
		}
		plain := ansi.Strip(view)
		if strings.Count(plain, "s3:DeleteObject") > 2 || strings.Contains(plain, "Error:") {
			t.Fatalf("%s: denial reported twice:\n%s", tc.name, plain)
		}
		lines := strings.Split(plain, "\n")
		if !strings.HasPrefix(strings.TrimLeft(lines[len(lines)-2], "│ "), "╰") {
			t.Fatalf("%s: notice is not just above the bottom border:\n%s", tc.name, plain)
		}
		assertFixtureBounds(t, view, 100, 30)

		a = layoutApp(100, 30)
		tc.setup(&a, plainErr)
		view = a.View()
		if noticeCount(view) != 0 || !strings.Contains(ansi.Strip(view), "connection reset by peer") {
			t.Fatalf("%s: a non-denial must stay a line:\n%s", tc.name, ansi.Strip(view))
		}
	}
}

func TestInlineNoticesReplaceTheMissingContent(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(a *App)
		want  []string
	}{
		{"files listing", func(a *App) {
			setBrowse(&a.buckets)
			a.buckets.errs.set(errBrowse, awstest.Denied("S3", "ListObjectsV2", "s3:ListBucket"))
		}, []string{"List files not permitted", "Press r to retry."}},
		{"access policy and users", func(a *App) { step(a, key("tab")) },
			[]string{"bucket policy isn't readable", "Needs s3:GetBucketPolicy", "Managed users can't be listed", "lack iam:ListUsers"}},
		{"details stats", func(a *App) { goToTab(&a.buckets, 2) },
			[]string{"Read bucket statistics not permitted: needs cloudwatch:GetMetricStatistics.", "Object count and size are unknown."}},
		{"users list", func(a *App) {
			a.screen = screenUsers
			a.users.list.loading = false
			a.users.setMessageError("", awstest.Denied("IAM", "ListUsers", "iam:ListUsers"))
		}, []string{"List users not permitted", "Press r to retry."}},
		{"bucket list", func(a *App) {
			a.screen = screenBuckets
			a.buckets.mode = bucketsList
			setBuckets(&a.buckets)
			a.buckets.listDenied = true
		}, []string{"This key can't list buckets.", "Needs s3:ListAllMyBuckets", "Press o to open a bucket by name"}},
	} {
		for _, width := range []int{60, 100, 160} {
			a := layoutApp(width, 40)
			tc.setup(&a)
			view := a.View()
			plain := ansi.Strip(view)
			if noticeCount(view) == 0 {
				t.Fatalf("%s at %d: no notice:\n%s", tc.name, width, plain)
			}
			flat := strings.Join(strings.Fields(strings.ReplaceAll(plain, "│", " ")), " ")
			for _, want := range tc.want {
				if !strings.Contains(flat, want) {
					t.Fatalf("%s at %d: missing %q:\n%s", tc.name, width, want, plain)
				}
			}
			if strings.Contains(plain, "Error:") {
				t.Fatalf("%s at %d: also reported as a status line:\n%s", tc.name, width, plain)
			}
			assertFixtureBounds(t, view, width, 40)
		}
	}
}

func TestDialogsShowDenialsAsNotices(t *testing.T) {
	a := layoutApp(100, 30)
	a.screen = screenBuckets
	a.buckets.mode = bucketsList
	step(&a, key("o"))
	a.buckets.errs.set(errOpen, awstest.Denied("S3", "HeadBucket", "s3:ListBucket"))
	if view := a.View(); noticeCount(view) != 1 || !strings.Contains(ansi.Strip(view), "Open bucket not permitted") {
		t.Fatalf("open-by-name:\n%s", ansi.Strip(view))
	}

	a = layoutApp(100, 30)
	step(&a, key("x"))
	a.buckets.errs.set(errDelete, awstest.Denied("S3", "DeleteObject", "s3:DeleteObject"))
	if view := a.View(); noticeCount(view) != 1 || strings.Contains(ansi.Strip(view), "Error:") {
		t.Fatalf("confirm delete:\n%s", ansi.Strip(view))
	}

	a = layoutApp(100, 30)
	step(&a, key("s"))
	if sharePopup(a.buckets) == nil {
		t.Fatal("s did not open share")
	}
	sharePopup(a.buckets).err = awstest.Denied("S3", "GetObject", "s3:GetObject")
	if view := a.View(); noticeCount(view) != 1 || strings.Contains(ansi.Strip(view), "Error:") {
		t.Fatalf("share:\n%s", ansi.Strip(view))
	}

	a = layoutApp(100, 30)
	a.buckets.popup = &transferReview{upload: true, source: "/tmp/x", key: "x", name: "x", path: a.buckets.openInput, checked: true,
		err: awstest.Denied("S3", "PutObject", "s3:PutObject")}
	if view := a.View(); noticeCount(view) != 1 || strings.Contains(ansi.Strip(view), "Error:") {
		t.Fatalf("upload review:\n%s", ansi.Strip(view))
	}
}

func TestActionDenialClearsOnTheNextKey(t *testing.T) {
	a := layoutApp(100, 30)
	a.buckets.errs.set(errDelete, awstest.Denied("S3", "DeleteObject", "s3:DeleteObject"))
	step(&a, key("!"))
	if a.buckets.errView == nil || !strings.Contains(errorDetails(a.buckets.errView.err), "s3:DeleteObject") {
		t.Fatal("! did not open the details of the denial")
	}
	step(&a, key("esc"))
	if noticeCount(a.View()) != 1 {
		t.Fatalf("notice gone after closing details:\n%s", ansi.Strip(a.View()))
	}
	step(&a, key("down"))
	if noticeCount(a.View()) != 0 {
		t.Fatalf("notice stayed after moving:\n%s", ansi.Strip(a.View()))
	}
}

// A section's notice offers "! details" only while ! opens its own error.
// When another error is on screen, ! opens that one, so the notice must
// not claim the key.
func TestSectionNoticeOffersDetailsOnlyForItsOwnError(t *testing.T) {
	for _, c := range []struct {
		name string
		tab  int
	}{{"managed users", 1}, {"statistics", 2}} {
		t.Run(c.name, func(t *testing.T) {
			a := layoutApp(100, 30)
			goToTab(&a.buckets, c.tab)
			if view := ansi.Strip(a.View()); !strings.Contains(view, "╰─ ! details") {
				t.Fatalf("the notice does not offer its details:\n%s", view)
			}
			other := awstest.Err("S3", "GetBucketTagging", 500, "InternalError", "We encountered an internal error.")
			a.buckets.errs.set(errOther, other)
			if a.buckets.visibleError() != other {
				t.Fatal("the other error is not the one ! opens")
			}
			if view := ansi.Strip(a.View()); strings.Contains(view, "╰─ ! details") {
				t.Fatalf("the notice offers ! details while ! opens another error:\n%s", view)
			}
		})
	}
}
