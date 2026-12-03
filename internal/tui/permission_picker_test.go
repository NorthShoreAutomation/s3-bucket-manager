package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/dcorbell/s3m/internal/model"
)

// Every permission choice, wherever it opens, offers the same three levels
// in the same words and takes the same keys.
func TestEveryPermissionPickerUsesTheSameWording(t *testing.T) {
	pickers := map[string]func(a *App){
		"access edit": func(a *App) {
			accessReadableScene(a)
			for range 3 { // past the bucket and both folders to the first user
				step(a, key("j"))
			}
			step(a, key("enter"))
		},
		"assign user": func(a *App) { assignScene(a); step(a, key("j")); step(a, key("enter")) },
		"add access":  func(a *App) { addAccessScene(a); step(a, key("enter")) },
		"new user":    func(a *App) { newUserScene(a, 3) },
		"user edit": func(a *App) {
			userAccessScene(a)
			step(a, key("e"))
		},
	}
	for name, open := range pickers {
		t.Run(name, func(t *testing.T) {
			a := layoutApp(100, 30)
			open(&a)
			view := ansi.Strip(a.View())
			for _, level := range []model.PermissionLevel{model.PermRead, model.PermReadWrite, model.PermReadWriteDelete} {
				if !strings.Contains(view, permissionLabel(level)+":") {
					t.Errorf("no %q choice:\n%s", permissionLabel(level), view)
				}
			}
			for _, old := range []string{"read-write", "Press 1, 2, or 3"} {
				if strings.Contains(view, old) {
					t.Errorf("old wording %q:\n%s", old, view)
				}
			}
			if !strings.Contains(view, "1/2/3 choose") {
				t.Errorf("no 1/2/3 choose hint:\n%s", view)
			}
		})
	}
}

// The confirmation after an Access edit names the levels in the picker's
// words, in the same User/Bucket/Current/Requested rows as the Bucket
// access review.
func TestAccessEditConfirmUsesThePickerWording(t *testing.T) {
	a := layoutApp(100, 30)
	accessReadableScene(&a)
	for range 3 { // past the bucket and both folders to the first user
		step(&a, key("j"))
	}
	step(&a, key("enter"))
	step(&a, key("1"))
	view := ansi.Strip(a.View())
	for _, row := range [][2]string{{"User", "demo-uploader"}, {"Bucket", "demo-media-archive"}, {"Current", "Read and upload"}, {"Requested", "Read"}} {
		if !hasRow(view, row[0], row[1]) {
			t.Errorf("no %s row %q:\n%s", row[0], row[1], view)
		}
	}
	if strings.Contains(view, "read-write") {
		t.Errorf("raw level in the confirmation:\n%s", view)
	}
}
