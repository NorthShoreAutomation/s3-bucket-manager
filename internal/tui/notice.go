package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// Permission notices are the one exception to "no boxes inside boxes": a
// missing permission gets its own red box so it is never mistaken for
// missing content.
var (
	noticeBorderStyle = lipgloss.NewStyle().Foreground(colorDanger)
	noticeTextStyle   = lipgloss.NewStyle().Foreground(colorDanger)
	// detailsKeyStyle is the details key in a notice or popup border.
	detailsKeyStyle = lipgloss.NewStyle().Foreground(colorDanger).Bold(true)
)

const noticeTitle = "Not permitted"

// noticeBox draws a rounded box in the error colour, exactly width columns
// wide, with title in the top border and lines wrapped (never truncated)
// inside one column of padding. The first line is bold.
func noticeBox(title string, lines []string, width int) string {
	return noticeBoxHint(title, lines, width, "")
}

// noticeBoxHint is noticeBox with "<key> details" in its bottom border
// (the key bold red) when key is set: details exist for the error behind
// the notice.
func noticeBoxHint(title string, lines []string, width int, key string) string {
	width = max(12, width)
	inner := width - 4
	var out []string
	label := truncate(title, max(1, width-8))
	top := "╭─┤ " + label + " ├"
	fill := max(0, width-ansi.StringWidth(top)-1)
	out = append(out, noticeBorderStyle.Render("╭─┤ ")+errorStyle.Render(label)+noticeBorderStyle.Render(" ├"+strings.Repeat("─", fill)+"╮"))
	side := noticeBorderStyle.Render("│")
	for i, line := range lines {
		if line == "" {
			continue
		}
		style := noticeTextStyle
		if i == 0 {
			style = errorStyle
		}
		for _, row := range strings.Split(wrapWords(line, inner), "\n") {
			out = append(out, side+" "+style.Render(row)+strings.Repeat(" ", max(0, inner-ansi.StringWidth(row)))+" "+side)
		}
	}
	bottom := noticeBorderStyle.Render("╰" + strings.Repeat("─", width-2) + "╯")
	if key != "" && width >= ansi.StringWidth(key)+14 {
		hint := " " + detailsKeyStyle.Render(key) + " " + "details" + " "
		bottom = noticeBorderStyle.Render("╰─") + hint + noticeBorderStyle.Render(strings.Repeat("─", max(0, width-3-ansi.StringWidth(hint)))+"╯")
	}
	out = append(out, bottom)
	return strings.Join(out, "\n")
}

// noticeLines is noticeBox split into lines, for panel bodies.
func noticeLines(title string, lines []string, width int) []string {
	return strings.Split(noticeBox(title, lines, width), "\n")
}

// noticeLinesHint is noticeBoxHint split into lines.
func noticeLinesHint(title string, lines []string, width int, key string) []string {
	return strings.Split(noticeBoxHint(title, lines, width, key), "\n")
}

// wrapWords wraps at word boundaries and breaks words longer than width.
func wrapWords(s string, width int) string {
	return ansi.Hardwrap(ansi.Wordwrap(s, width, ""), width, true)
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

var (
	ctaBorderStyle = lipgloss.NewStyle().Foreground(colorPrimary)
	ctaTitleStyle  = lipgloss.NewStyle().Foreground(colorPrimary).Bold(true)
	// keyCapStyle marks a key to press inside a call to action. Reverse
	// video keeps it visible without colour.
	keyCapStyle = lipgloss.NewStyle().Foreground(colorPrimary).Bold(true).Reverse(true)
)

// ctaPadX is the space either side of the call-to-action text.
const ctaPadX = 4

// ctaLines is the "Open a bucket" call to action: one action in an accent
// rounded box with room around it, centred in inner columns. compact drops
// the blank rows inside the box for short terminals.
func ctaLines(inner int, compact bool) []string {
	text := "Press " + keyCapStyle.Render(" o ") + " to open a bucket by name"
	textWidth := ansi.StringWidth(text)
	width := min(inner, textWidth+2*ctaPadX+2)
	room := width - 2
	if textWidth > room {
		text = ansi.Truncate(text, room, "…")
		textWidth = ansi.StringWidth(text)
	}
	title := "Open a bucket"
	top := ctaBorderStyle.Render("╭─┤ ") + ctaTitleStyle.Render(title) + ctaBorderStyle.Render(" ├"+strings.Repeat("─", max(0, width-ansi.StringWidth(title)-7))+"╮")
	side := ctaBorderStyle.Render("│")
	blank := side + strings.Repeat(" ", room) + side
	left := (room - textWidth) / 2
	middle := side + strings.Repeat(" ", left) + text + strings.Repeat(" ", room-left-textWidth) + side
	bottom := ctaBorderStyle.Render("╰" + strings.Repeat("─", width-2) + "╯")
	out := []string{top, blank, middle, blank, bottom}
	if compact {
		out = []string{top, middle, bottom}
	}
	indent := strings.Repeat(" ", max(0, (inner-width)/2))
	for i := range out {
		out[i] = indent + out[i]
	}
	return out
}
