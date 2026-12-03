package tui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/dcorbell/s3m/internal/awstest"
	"github.com/dcorbell/s3m/internal/model"
)

// detailsOpen reports whether the app shows an error details view.
func detailsOpen(a App) bool { return strings.Contains(ansi.Strip(a.View()), "WHAT HAPPENED") }

// On every screen with an error, the notice offers "! details"; ! and
// ctrl+o open the details for that error, Esc closes them, and E and e do
// not open them.
func TestBangOpensDetailsOnEveryScreen(t *testing.T) {
	denied := awstest.Denied("S3", "DeleteObject", "s3:DeleteObject")
	iamDenied := awstest.Denied("IAM", "DeleteUser", "iam:DeleteUser")
	for _, tc := range []struct {
		name  string
		setup func(a *App)
		shows string // the error line, when the screen has one
		op    string // the operation the details name
	}{
		{"files", func(a *App) { a.buckets.errs.set(errDelete, denied) }, "Delete not permitted", "DeleteObject"},
		{"files listing denied", func(a *App) { layoutSceneNamed(t, "files-list-denied").setup(a) }, "List files not permitted", "ListObjectsV2"},
		{"bucket list denied", func(a *App) { layoutSceneNamed(t, "buckets-denied").setup(a) }, "List buckets not permitted", "ListBuckets"},
		{"access users denied", func(a *App) { goToTab(&a.buckets, 1) }, "List users not permitted", "ListUsers"},
		{"details stats denied", func(a *App) { goToTab(&a.buckets, 2) }, "Read bucket statistics not permitted", "GetMetricStatistics"},
		{"access", func(a *App) { goToTab(&a.buckets, 1); a.buckets.errs.set(errPrefixes, denied) }, "", "DeleteObject"},
		{"access listing denied", func(a *App) {
			goToTab(&a.buckets, 1)
			step(a, bucketErrorMsg{err: awstest.Denied("S3", "ListObjectsV2", "s3:ListBucket"), kind: errPrefixes, bucket: "demo-media-archive", request: a.buckets.open.prefixLoad.next()})
		}, "List files not permitted", "ListObjectsV2"},
		{"users", func(a *App) {
			layoutSceneNamed(t, "users-list").setup(a)
			a.users.setMessageError("", iamDenied)
		}, "", "DeleteUser"},
		{"user access", func(a *App) {
			layoutSceneNamed(t, "user-access").setup(a)
			a.users.detail.load = 3
			step(a, usersResultMsg{id: 3, kind: "access", username: "demo-uploader", err: awstest.Denied("IAM", "GetUserPolicy", "iam:GetUserPolicy")})
		}, "Read user access not permitted", "GetUserPolicy"},
		{"keys", func(a *App) {
			layoutSceneNamed(t, "user-keys").setup(a)
			a.users.setDetailError(iamDenied)
		}, "", "DeleteUser"},
		{"popup", func(a *App) {
			openFailure(a, &failurePopup{title: "Deletion stopped partway", err: denied, lines: []string{"x"}})
		}, "", "DeleteObject"},
		{"profile dialog", func(a *App) {
			openProfileDialog(a, &profileDialog{names: []string{"dev-profile"}, current: "dev-profile", err: denied, ident: map[string]profileOutcome{}})
		}, "", "DeleteObject"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := layoutApp(100, 30)
			tc.setup(&base)
			view := ansi.Strip(base.View())
			if !strings.Contains(view, "! details") || strings.Contains(view, "E: Details") {
				t.Fatalf("the notice does not offer ! details:\n%s", view)
			}
			if tc.shows != "" && !strings.Contains(view, tc.shows) {
				t.Fatalf("no %q:\n%s", tc.shows, view)
			}
			for _, k := range []string{"E", "e"} {
				e := layoutApp(100, 30)
				tc.setup(&e)
				if step(&e, key(k)); detailsOpen(e) {
					t.Fatalf("%s opened details", k)
				}
			}
			for _, k := range []tea.KeyMsg{key("!"), key("ctrl+o")} {
				a := layoutApp(100, 30)
				tc.setup(&a)
				step(&a, k)
				if !detailsOpen(a) || !strings.Contains(ansi.Strip(a.View()), tc.op) {
					t.Fatalf("%s did not open details for %s:\n%s", k, tc.op, ansi.Strip(a.View()))
				}
				step(&a, key("esc"))
				if detailsOpen(a) {
					t.Fatal("Esc did not close details")
				}
			}
		})
	}
}

func TestBangIsTypedIntoFocusedFields(t *testing.T) {
	// The Files filter.
	a := layoutApp(100, 30)
	a.buckets.errs.set(errDelete, awstest.Denied("S3", "DeleteObject", "s3:DeleteObject"))
	step(&a, key("/"))
	step(&a, key("!"))
	if detailsOpen(a) || !strings.Contains(a.buckets.filterInput.Value(), "!") {
		t.Fatalf("filter: details %v, value %q", detailsOpen(a), a.buckets.filterInput.Value())
	}
	// A typed confirmation, with its notice pointing at ctrl+o.
	a = layoutApp(100, 30)
	step(&a, key("x"))
	a.buckets.errs.set(errDelete, awstest.Denied("S3", "DeleteObject", "s3:DeleteObject"))
	step(&a, key("!"))
	if detailsOpen(a) || a.buckets.confirm.field.input.Value() != "!" {
		t.Fatalf("confirmation: details %v, value %q", detailsOpen(a), a.buckets.confirm.field.input.Value())
	}
	if view := ansi.Strip(a.View()); !strings.Contains(view, "ctrl+o details") {
		t.Fatalf("dialog does not say ctrl+o:\n%s", view)
	}
	step(&a, key("ctrl+o"))
	if !detailsOpen(a) {
		t.Fatal("ctrl+o did not open details from the dialog")
	}
	// The users filter.
	u := sceneApp(t, "users-list", 100, 30)
	u.users.list.items = append(u.users.list.items, userItem{name: "x"})
	u.users.setMessageError("", awstest.Denied("IAM", "DeleteUser", "iam:DeleteUser"))
	step(&u, key("/"))
	step(&u, key("!"))
	if detailsOpen(u) || !strings.Contains(u.users.list.filter.query, "!") {
		t.Fatalf("users filter: details %v", detailsOpen(u))
	}
}

func TestEStillEditsOnAccessAndUsers(t *testing.T) {
	a := sceneApp(t, "user-access", 100, 30)
	a.users.setDetailError(awstest.Denied("IAM", "GetUserPolicy", "iam:GetUserPolicy"))
	a.users.detail.items = []model.BucketAccess{{Bucket: "demo-media-archive", Permission: model.PermReadWrite}}
	step(&a, key("e"))
	if detailsOpen(a) || usersModeOf(a.users) != usersDetailPickPerm {
		t.Fatalf("e on user access: mode %v, details %v", usersModeOf(a.users), detailsOpen(a))
	}
	b := layoutApp(100, 30)
	goToTab(&b.buckets, 1)
	openItem(&b.buckets).policyKnown = true
	b.buckets.errs.set(errDelete, awstest.Denied("S3", "DeleteObject", "s3:DeleteObject"))
	step(&b, key("e"))
	if detailsOpen(b) || b.buckets.mode != bucketDetailConfirm {
		t.Fatalf("e on Access: mode %v, details %v", b.buckets.mode, detailsOpen(b))
	}
}

func TestNoticeBorderCarriesTheDetailsKey(t *testing.T) {
	lines := []string{"Delete not permitted: these credentials lack s3:DeleteObject."}
	for _, width := range []int{56, 96} {
		box := strings.Split(ansi.Strip(strings.Join(noticeLines(noticeTitle, lines, width, "!"), "\n")), "\n")
		bottom := box[len(box)-1]
		if !strings.HasPrefix(bottom, "╰─ ! details ─") || ansi.StringWidth(bottom) != width {
			t.Fatalf("bottom border at %d = %q", width, bottom)
		}
		for _, l := range box {
			if ansi.StringWidth(l) != width {
				t.Fatalf("row %q is %d wide, want %d", l, ansi.StringWidth(l), width)
			}
		}
		if plain := ansi.Strip(strings.Join(noticeLines(noticeTitle, lines, width, ""), "\n")); strings.Contains(plain, "details") {
			t.Fatalf("a notice without details has a hint: %q", plain)
		}
	}
	withColorProfile(t, termenv.TrueColor)
	if !strings.Contains(strings.Join(noticeLines(noticeTitle, lines, 60, "!"), "\n"), detailsKeyStyle.Render("!")) {
		t.Fatal("the key is not bold red")
	}
	// At 60 columns the notice in Files still fits with its hint.
	a := layoutApp(60, 20)
	a.buckets.errs.set(errDelete, awstest.Denied("S3", "DeleteObject", "s3:DeleteObject"))
	view := a.View()
	assertFixtureBounds(t, view, 60, 20)
	if !strings.Contains(ansi.Strip(view), "╰─ ! details ─") || strings.Contains(ansi.Strip(view), "Details") && strings.Contains(ansi.Strip(view), ": Details") {
		t.Fatalf("Files notice at 60:\n%s", ansi.Strip(view))
	}
}

func TestOneLineErrorsEndWithADimDetailsHint(t *testing.T) {
	a := layoutApp(100, 30)
	a.buckets.errs.set(errDelete, errors.New("connection reset by peer"))
	view := ansi.Strip(a.View())
	if !strings.Contains(view, "! details") || strings.Contains(view, ": Details") {
		t.Fatalf("status line:\n%s", view)
	}
}

func TestCommandsListDetailsOnlyWithAnError(t *testing.T) {
	a := layoutApp(100, 30)
	step(&a, key("?"))
	if strings.Contains(ansi.Strip(a.View()), "Error details") {
		t.Fatal("Commands lists details with no error")
	}
	a = layoutApp(100, 30)
	a.buckets.errs.set(errDelete, awstest.Denied("S3", "DeleteObject", "s3:DeleteObject"))
	step(&a, key("?"))
	if !strings.Contains(ansi.Strip(a.View()), "Error details") {
		t.Fatalf("Commands lacks ! Error details:\n%s", ansi.Strip(a.View()))
	}
}
