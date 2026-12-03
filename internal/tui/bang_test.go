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

func TestBangOpensDetailsOnEveryScreen(t *testing.T) {
	denied := awstest.Denied("S3", "DeleteObject", "s3:DeleteObject")
	iamDenied := awstest.Denied("IAM", "DeleteUser", "iam:DeleteUser")
	for _, tc := range []struct {
		name  string
		setup func(a *App)
	}{
		{"files", func(a *App) { a.buckets.setError("delete", denied) }},
		{"access", func(a *App) { a.buckets.detailTab = 1; a.buckets.setError("prefixes", denied) }},
		{"users", func(a *App) {
			layoutSceneNamed(t, "users-list").setup(a)
			a.users.setMessageError("", iamDenied)
		}},
		{"user access", func(a *App) {
			layoutSceneNamed(t, "user-access").setup(a)
			a.users.detailError, a.users.detailErr = true, iamDenied
		}},
		{"keys", func(a *App) {
			layoutSceneNamed(t, "user-keys").setup(a)
			a.users.detailError, a.users.detailErr = true, iamDenied
		}},
		{"popup", func(a *App) {
			a.popup = &failurePopup{title: "Deletion stopped partway", err: denied, lines: []string{"x"}}
		}},
		{"profile dialog", func(a *App) {
			a.profiles = &profileDialog{names: []string{"dev-profile"}, current: "dev-profile", err: denied, ident: map[string]profileOutcome{}}
		}},
	} {
		for _, k := range []tea.KeyMsg{key("!"), key("ctrl+o")} {
			e := layoutApp(100, 30)
			tc.setup(&e)
			if step(&e, key("E")); detailsOpen(e) {
				t.Fatalf("%s: E opened details", tc.name)
			}
			a := layoutApp(100, 30)
			tc.setup(&a)
			step(&a, k)
			if !detailsOpen(a) {
				t.Fatalf("%s: %s did not open details:\n%s", tc.name, k, ansi.Strip(a.View()))
			}
			step(&a, key("esc"))
			if detailsOpen(a) {
				t.Fatalf("%s: Esc did not close details", tc.name)
			}
		}
	}
}

func TestBangIsTypedIntoFocusedFields(t *testing.T) {
	// The Files filter.
	a := layoutApp(100, 30)
	a.buckets.setError("delete", awstest.Denied("S3", "DeleteObject", "s3:DeleteObject"))
	step(&a, key("/"))
	step(&a, key("!"))
	if detailsOpen(a) || !strings.Contains(a.buckets.filterInput.Value(), "!") {
		t.Fatalf("filter: details %v, value %q", detailsOpen(a), a.buckets.filterInput.Value())
	}
	// A typed confirmation, with its notice pointing at ctrl+o.
	a = layoutApp(100, 30)
	step(&a, key("x"))
	a.buckets.setError("delete", awstest.Denied("S3", "DeleteObject", "s3:DeleteObject"))
	step(&a, key("!"))
	if detailsOpen(a) || a.buckets.confirmField.input.Value() != "!" {
		t.Fatalf("confirmation: details %v, value %q", detailsOpen(a), a.buckets.confirmField.input.Value())
	}
	if view := ansi.Strip(a.View()); !strings.Contains(view, "ctrl+o details") {
		t.Fatalf("dialog does not say ctrl+o:\n%s", view)
	}
	step(&a, key("ctrl+o"))
	if !detailsOpen(a) {
		t.Fatal("ctrl+o did not open details from the dialog")
	}
	// The users filter.
	u := layoutApp(100, 30)
	layoutSceneNamed(t, "users-list").setup(&u)
	u.users.items = append(u.users.items, userItem{name: "x"})
	u.users.setMessageError("", awstest.Denied("IAM", "DeleteUser", "iam:DeleteUser"))
	step(&u, key("/"))
	step(&u, key("!"))
	if detailsOpen(u) || !strings.Contains(u.users.filter.query, "!") {
		t.Fatalf("users filter: details %v", detailsOpen(u))
	}
}

func TestEStillEditsOnAccessAndUsers(t *testing.T) {
	a := layoutApp(100, 30)
	layoutSceneNamed(t, "user-access").setup(&a)
	a.users.detailError, a.users.detailErr = true, awstest.Denied("IAM", "GetUserPolicy", "iam:GetUserPolicy")
	a.users.detailAccess = []model.BucketAccess{{Bucket: "demo-media-archive", Permission: model.PermReadWrite}}
	step(&a, key("e"))
	if detailsOpen(a) || a.users.mode != usersDetailPickPerm {
		t.Fatalf("e on user access: mode %v, details %v", a.users.mode, detailsOpen(a))
	}
	b := layoutApp(100, 30)
	b.buckets.detailTab = 1
	b.buckets.items[0].policyKnown = true
	b.buckets.setError("delete", awstest.Denied("S3", "DeleteObject", "s3:DeleteObject"))
	step(&b, key("e"))
	if detailsOpen(b) || b.buckets.mode != bucketDetailConfirm {
		t.Fatalf("e on Access: mode %v, details %v", b.buckets.mode, detailsOpen(b))
	}
}

func TestNoticeBorderCarriesTheDetailsKey(t *testing.T) {
	lines := []string{"Delete not permitted: these credentials lack s3:DeleteObject."}
	for _, width := range []int{56, 96} {
		box := strings.Split(ansi.Strip(noticeBoxHint(noticeTitle, lines, width, "!")), "\n")
		bottom := box[len(box)-1]
		if !strings.HasPrefix(bottom, "╰─ ! details ─") || ansi.StringWidth(bottom) != width {
			t.Fatalf("bottom border at %d = %q", width, bottom)
		}
		for _, l := range box {
			if ansi.StringWidth(l) != width {
				t.Fatalf("row %q is %d wide, want %d", l, ansi.StringWidth(l), width)
			}
		}
		if plain := ansi.Strip(noticeBox(noticeTitle, lines, width)); strings.Contains(plain, "details") {
			t.Fatalf("a notice without details has a hint: %q", plain)
		}
	}
	withColorProfile(t, termenv.TrueColor)
	if !strings.Contains(noticeBoxHint(noticeTitle, lines, 60, "!"), detailsKeyStyle.Render("!")) {
		t.Fatal("the key is not bold red")
	}
	// At 60 columns the notice in Files still fits with its hint.
	a := layoutApp(60, 20)
	a.buckets.setError("delete", awstest.Denied("S3", "DeleteObject", "s3:DeleteObject"))
	view := a.View()
	assertFixtureBounds(t, view, 60, 20)
	if !strings.Contains(ansi.Strip(view), "╰─ ! details ─") || strings.Contains(ansi.Strip(view), "Details") && strings.Contains(ansi.Strip(view), ": Details") {
		t.Fatalf("Files notice at 60:\n%s", ansi.Strip(view))
	}
}

func TestOneLineErrorsEndWithADimDetailsHint(t *testing.T) {
	a := layoutApp(100, 30)
	a.buckets.setError("delete", errors.New("connection reset by peer"))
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
	a.buckets.setError("delete", awstest.Denied("S3", "DeleteObject", "s3:DeleteObject"))
	step(&a, key("?"))
	if !strings.Contains(ansi.Strip(a.View()), "Error details") {
		t.Fatalf("Commands lacks ! Error details:\n%s", ansi.Strip(a.View()))
	}
}
