package tui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

const noticeTitle = "Not permitted"

// noteBox is a boxed note pinned under a screen's list, for text a status
// line would cut short (the self-read note), or nil when note is "". It is
// in the warning tone and wraps, like a permission notice.
func noteBox(note string, width int) []string {
	if note == "" {
		return nil
	}
	width = max(12, width)
	p := panel{tabs: []string{"Note"}, tone: popupWarn, lines: wrap(clean(note), innerWidth(width))}
	return p.box(width)
}

// pinned is the denial notice when there is one, else the note box.
func pinned(denial []string, note string, width int) []string {
	if denial != nil {
		return denial
	}
	return noteBox(note, width)
}

// selfReadNote is the note for writes that left out self-read for names
// (one user's write passes just that user), or "".
func selfReadNote(names ...string) string {
	if len(names) == 0 {
		return ""
	}
	return "Self-read left out for " + quoteNames(names) + ". " + awsClient.SelfReadOmittedNote
}

// noticeLines is a permission notice exactly width columns wide: a panel
// in the error tone, as tall as its text, with title in the top border and
// lines wrapped (never truncated) inside one column of padding. The first
// line is bold. With key set, "<key> details" (the key bold red) sits in
// the bottom border when the box is wide enough: details exist for the
// error behind the notice.
func noticeLines(title string, lines []string, width int, key string) []string {
	width = max(12, width)
	p := panel{tabs: []string{title}, tone: popupError}
	for i, line := range lines {
		if line == "" {
			continue
		}
		style := noticeTextStyle
		if i == 0 {
			style = errorStyle
		}
		for _, row := range wrap(line, innerWidth(width)) {
			p.lines = append(p.lines, style.Render(row))
		}
	}
	if key != "" {
		p.hints = []keyHint{{key, "details"}}
	}
	return p.box(width)
}

// isDenial reports whether err is a permission denial.
func isDenial(err error) bool {
	return err != nil && deniedIAM(err)
}

// denialLines is the wording of a denial notice, from the same source as
// errorLine: the plain message, then the missing action or reason, then
// what it means for the user (optional).
func denialLines(err error, means string) []string {
	lines := []string{errorLine(err)}
	if f := awsClient.Explain(err); f != nil {
		switch {
		case f.Reason == awsClient.ReasonBlockPublicAccess:
		case f.Action != "" && !strings.Contains(lines[0], f.Action):
			lines = append(lines, "Needs "+clean(f.Action))
		case f.Reason != awsClient.ReasonNone && !strings.Contains(lines[0], f.Reason.String()):
			lines = append(lines, clean(f.Reason.String()))
		}
	}
	if means != "" {
		lines = append(lines, means)
	}
	return lines
}

// ctaPadX is the space either side of the call-to-action text.
const ctaPadX = 4

// ctaLines is the "Open a bucket" call to action: one action in an accent
// panel with room around it, centred in inner columns. compact drops the
// blank rows inside the box for short terminals.
func ctaLines(inner int, compact bool) []string {
	text := "Press " + keyCapStyle.Render(" o ") + " to open a bucket by name"
	width := min(inner, ansi.StringWidth(text)+2*ctaPadX+2)
	line := centre(truncate(text, innerWidth(width)), innerWidth(width))
	p := panel{tabs: []string{"Open a bucket"}, tone: popupAccent, lines: []string{"", line, ""}}
	if compact {
		p.lines = []string{line}
	}
	return indentLines(p.box(width), max(0, (inner-width)/2))
}
