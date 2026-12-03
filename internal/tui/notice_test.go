package tui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/dcorbell/s3m/internal/awstest"
)

func TestNoticeBoxBorderTitleAndWrapping(t *testing.T) {
	lines := []string{"Delete not permitted: these credentials lack s3:DeleteObject.", "Needs s3:DeleteObject", "The file was not deleted and is still in the bucket."}
	for _, width := range []int{60, 100, 160, 24} {
		box := noticeBox(noticeTitle, lines, width)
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
		{"files action", func(a *App, err error) { a.buckets.setError("delete", err) }},
		{"access action", func(a *App, err error) {
			a.buckets.clearError("users")
			a.buckets.items[0].policyKnown, a.buckets.policyNote = true, ""
			step(a, tea.KeyMsg{Type: tea.KeyTab})
			a.buckets.setError("access", err)
		}},
		{"bucket list action", func(a *App, err error) {
			a.screen = screenBuckets
			a.buckets.mode = bucketsList
			a.buckets.setError("delete-bucket", err)
		}},
		{"users list action", func(a *App, err error) {
			a.screen = screenUsers
			a.users.loading = false
			a.users.items = []userItem{{name: "demo-uploader"}}
			a.users.setMessageError("", err)
		}},
		{"user keys action", func(a *App, err error) {
			a.screen = screenUsers
			a.users.mode = usersKeys
			a.users.detailUser = "demo-uploader"
			a.users.keyListKnown = true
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
			a.buckets.browseItems = nil
			a.buckets.setError("browse", awstest.Denied("S3", "ListObjectsV2", "s3:ListBucket"))
		}, []string{"List files not permitted", "Press r to retry."}},
		{"access policy and users", func(a *App) { step(a, tea.KeyMsg{Type: tea.KeyTab}) },
			[]string{"bucket policy isn't readable", "Needs s3:GetBucketPolicy", "Managed users can't be listed", "Needs iam:ListUsers"}},
		{"details stats", func(a *App) { a.buckets.detailTab = 2 },
			[]string{"Storage statistics aren't available", "Needs cloudwatch:GetMetricStatistics"}},
		{"users list", func(a *App) {
			a.screen = screenUsers
			a.users.loading = false
			a.users.setMessageError("", awstest.Denied("IAM", "ListUsers", "iam:ListUsers"))
		}, []string{"List users not permitted", "Press r to retry."}},
		{"bucket list", func(a *App) {
			a.screen = screenBuckets
			a.buckets.mode = bucketsList
			a.buckets.items, a.buckets.fullBuckets = nil, nil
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
	a.buckets.setError("open", awstest.Denied("S3", "HeadBucket", "s3:ListBucket"))
	if view := a.View(); noticeCount(view) != 1 || !strings.Contains(ansi.Strip(view), "Open bucket not permitted") {
		t.Fatalf("open-by-name:\n%s", ansi.Strip(view))
	}

	a = layoutApp(100, 30)
	step(&a, key("x"))
	a.buckets.setError("delete", awstest.Denied("S3", "DeleteObject", "s3:DeleteObject"))
	if view := a.View(); noticeCount(view) != 1 || strings.Contains(ansi.Strip(view), "Error:") {
		t.Fatalf("confirm delete:\n%s", ansi.Strip(view))
	}

	a = layoutApp(100, 30)
	step(&a, key("s"))
	if a.buckets.share == nil {
		t.Fatal("s did not open share")
	}
	a.buckets.share.err = awstest.Denied("S3", "GetObject", "s3:GetObject")
	a.buckets.share.errText = errorLine(a.buckets.share.err)
	if view := a.View(); noticeCount(view) != 1 || strings.Contains(ansi.Strip(view), "Error:") {
		t.Fatalf("share:\n%s", ansi.Strip(view))
	}

	a = layoutApp(100, 30)
	a.buckets.transferReview = &transferReview{upload: true, source: "/tmp/x", key: "x", name: "x", path: a.buckets.openInput, checked: true,
		err: awstest.Denied("S3", "PutObject", "s3:PutObject")}
	if view := a.View(); noticeCount(view) != 1 || strings.Contains(ansi.Strip(view), "Error:") {
		t.Fatalf("upload review:\n%s", ansi.Strip(view))
	}
}

func TestActionDenialClearsOnTheNextKey(t *testing.T) {
	a := layoutApp(100, 30)
	a.buckets.setError("delete", awstest.Denied("S3", "DeleteObject", "s3:DeleteObject"))
	step(&a, key("!"))
	if !strings.Contains(a.buckets.inspectText, "s3:DeleteObject") {
		t.Fatal("! did not open the details of the denial")
	}
	step(&a, tea.KeyMsg{Type: tea.KeyEsc})
	if noticeCount(a.View()) != 1 {
		t.Fatalf("notice gone after closing details:\n%s", ansi.Strip(a.View()))
	}
	step(&a, tea.KeyMsg{Type: tea.KeyDown})
	if noticeCount(a.View()) != 0 {
		t.Fatalf("notice stayed after moving:\n%s", ansi.Strip(a.View()))
	}
}
