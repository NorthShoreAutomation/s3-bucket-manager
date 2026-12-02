package tui

import (
	"errors"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// stoppedDeleteError is a bulk, folder or bucket delete that stopped after
// removing some objects. bucket is set when the bucket itself was being
// deleted.
type stoppedDeleteError struct {
	bucket  string
	removed int64
	err     error
}

func (e *stoppedDeleteError) Error() string { return e.err.Error() }
func (e *stoppedDeleteError) Unwrap() error { return e.err }

// failurePopup is a modal for a failure that left things half done, or for
// credentials that stopped working mid-session. While it is open only
// Enter (dismiss) and e (details) do anything.
type failurePopup struct {
	title   string
	lines   []string // what was completed, what wasn't, what to do next
	err     error
	details bool
	offset  int
}

// popupFor returns the modal for err, or nil when err is reported in the
// usual way. started says whether this session has already worked, so
// rejected credentials mean they expired rather than were never valid.
func popupFor(err error, started bool) *failurePopup {
	if err == nil {
		return nil
	}
	var userCreate *awsClient.PartialUserCreationError
	var userDelete *awsClient.PartialUserDeletionError
	var bucketCreate *awsClient.PartialBucketCreationError
	var stopped *stoppedDeleteError
	var loosened *awsClient.PublicSettingsLoosenedError
	switch {
	case errors.As(err, &userCreate):
		return &failurePopup{title: "User creation stopped partway", err: err, lines: []string{
			fmt.Sprintf("Done: user %q was created.", userCreate.Username),
			fmt.Sprintf("Not done: %s failed. %s", userCreate.Step, sentence(errorLine(userCreate.Err))),
			"Next: review the user in IAM before retrying. Creating it again will fail because it exists.",
		}}
	case errors.As(err, &userDelete):
		done := "nothing"
		if len(userDelete.Completed) > 0 {
			done = strings.Join(userDelete.Completed, ", ")
		}
		return &failurePopup{title: "Deletion stopped partway", err: err, lines: []string{
			"Done: " + done + ".",
			fmt.Sprintf("Not done: stopped at %s. %s The user %q still exists.", userDelete.Step, sentence(errorLine(userDelete.Err)), userDelete.Username),
			"Next: fix the cause, then delete the user again.",
		}}
	case errors.As(err, &bucketCreate):
		return &failurePopup{title: "Bucket created partway", err: err, lines: []string{
			fmt.Sprintf("Done: bucket %q was created.", bucketCreate.Bucket),
			"Not done: public access setup failed. " + sentence(errorLine(bucketCreate.Err)),
			"Next: inspect the bucket's Access tab before retrying.",
		}}
	case errors.As(err, &stopped) && stopped.bucket != "":
		return &failurePopup{title: "Bucket deletion stopped partway", err: err, lines: []string{
			fmt.Sprintf("Done: %s objects were removed. They can't be restored.", formatWithCommas(stopped.removed)),
			fmt.Sprintf("Not done: bucket %q still exists. %s", stopped.bucket, sentence(errorLine(stopped.err))),
			"Next: fix the cause, then delete the bucket again to remove the rest.",
		}}
	case errors.As(err, &stopped):
		return &failurePopup{title: "Deletion stopped partway", err: err, lines: []string{
			fmt.Sprintf("Done: %s objects were removed. They can't be restored.", formatWithCommas(stopped.removed)),
			"Not done: the remaining objects were not deleted. " + sentence(errorLine(stopped.err)),
			"Next: the folder reloads to show what remains. Fix the cause, then delete again.",
		}}
	case errors.As(err, &loosened):
		return &failurePopup{title: "Public settings left changed", err: err, lines: []string{
			"Done: the bucket's Block Public Access settings were loosened.",
			fmt.Sprintf("Not done: the public grant for %q was not applied, and the previous settings could not be put back.", loosened.Prefix),
			"Next: check Block Public Access for this bucket before doing anything else, then retry.",
		}}
	}
	if f := awsClient.Explain(err); started && f != nil && f.Kind == awsClient.KindCredentials {
		return &failurePopup{title: "Credentials stopped working", err: err, lines: []string{
			"Done: s3m worked with these credentials earlier in this session.",
			"Not done: AWS now rejects them, so nothing more can be loaded or changed.",
			"Next: renew the credentials (for example, sign in again), then press r. Or press p to switch profile.",
		}}
	}
	return nil
}

// update handles a key while the popup is open. It returns false when the
// popup closes.
func (p *failurePopup) update(k tea.KeyMsg) bool {
	if p.details {
		switch k.String() {
		case "esc", "enter":
			p.details, p.offset = false, 0
		case "up", "k":
			p.offset = max(0, p.offset-1)
		case "down", "j":
			p.offset++
		}
		return true
	}
	switch k.String() {
	case "enter":
		return false
	case "e":
		p.details = true
	}
	return true
}

// render draws the popup centred over base, with a red border.
func (p *failurePopup) render(base string, width, height int) string {
	if p.details {
		return renderScrollablePanel("Error details", errorDetails(p.err), "Up/Down: Scroll  Esc: Back", width, height, p.offset)
	}
	dw := max(20, min(width-4, 72))
	inner := dw - 4
	side := noticeBorderStyle.Render("│")
	title := truncate(p.title, max(1, dw-8))
	out := []string{noticeBorderStyle.Render("╭─┤ ") + errorStyle.Render(title) + noticeBorderStyle.Render(" ├"+strings.Repeat("─", max(0, dw-ansi.StringWidth(title)-7))+"╮")}
	row := func(text string) {
		out = append(out, side+" "+text+strings.Repeat(" ", max(0, inner-ansi.StringWidth(text)))+" "+side)
	}
	for i, line := range p.lines {
		if i > 0 {
			row("")
		}
		for _, wrapped := range strings.Split(wrapWords(line, inner), "\n") {
			row(wrapped)
		}
	}
	hints := " " + accentStyle.Render("Enter") + " ok " + noticeBorderStyle.Render("·") + " " + accentStyle.Render("e") + " details "
	out = append(out, noticeBorderStyle.Render("╰─")+hints+noticeBorderStyle.Render(strings.Repeat("─", max(0, dw-ansi.StringWidth(hints)-3))+"╯"))
	if len(out) > height {
		out = append(out[:height-1], out[len(out)-1])
	}
	return overlay(base, strings.Join(out, "\n"), width, height)
}

// errorSlot is one place an error is shown, and how to clear it there.
type errorSlot struct {
	err   error
	clear func(a *App)
}

func (a App) errorSlots() []errorSlot {
	var slots []errorSlot
	for _, e := range a.buckets.errs {
		kind := e.kind
		slots = append(slots, errorSlot{e.err, func(a *App) { a.buckets.clearError(kind) }})
	}
	if a.users.messageError && a.users.messageErr != nil {
		slots = append(slots, errorSlot{a.users.messageErr, func(a *App) {
			a.users.message, a.users.messageError, a.users.messageErr = "", false, nil
		}})
	}
	if a.users.detailError && a.users.detailErr != nil {
		slots = append(slots, errorSlot{a.users.detailErr, func(a *App) {
			a.users.detailMessage, a.users.detailError, a.users.detailErr = "", false, nil
		}})
	}
	return slots
}

// sameError compares errors by identity without panicking on error values
// of uncomparable types.
func sameError(x, y error) (same bool) {
	defer func() {
		if recover() != nil {
			same = false
		}
	}()
	return x == y
}

// openPopup opens a popup for any error that appeared since before, and
// moves that error out of its slot so it is reported once.
func (a *App) openPopup(before []errorSlot) {
	if a.popup != nil {
		return
	}
	for _, slot := range a.errorSlots() {
		seen := false
		for _, old := range before {
			if sameError(old.err, slot.err) {
				seen = true
				break
			}
		}
		if seen {
			continue
		}
		if p := popupFor(slot.err, a.started); p != nil {
			a.popup = p
			slot.clear(a)
			return
		}
	}
}
