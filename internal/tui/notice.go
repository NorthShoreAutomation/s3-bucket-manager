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
		case f.Reason == "Block Public Access":
		case f.Action != "" && !strings.Contains(lines[0], f.Action):
			lines = append(lines, "Needs "+clean(f.Action))
		case f.Reason != "" && !strings.Contains(lines[0], f.Reason):
			lines = append(lines, clean(f.Reason))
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

// ctaMaxWidth is the widest a call-to-action box grows.
const ctaMaxWidth = 50

// ctaLines is the "Open a bucket" call to action: an accent rounded box,
// centred in inner columns, naming the keys that get the user somewhere
// when no bucket can be listed. profiles adds the profile switch.
func ctaLines(inner int, profiles bool) []string {
	width := max(12, min(ctaMaxWidth, inner-4))
	room := width - 4
	keyLine := func(k, rest string) string {
		return "Press " + keyCapStyle.Render(" "+k+" ") + " " + rest
	}
	rows := []string{keyLine("o", "to open a bucket by name"), dimStyle.Render("e.g. my-bucket or s3://my-bucket/folder/")}
	if profiles {
		rows = append(rows, keyLine("p", "to switch profile"))
	}
	title := "Open a bucket"
	top := ctaBorderStyle.Render("╭─┤ ") + ctaTitleStyle.Render(title) + ctaBorderStyle.Render(" ├"+strings.Repeat("─", max(0, width-ansi.StringWidth(title)-7))+"╮")
	out := []string{top}
	side := ctaBorderStyle.Render("│")
	for _, row := range rows {
		if ansi.StringWidth(row) > room {
			row = ansi.Truncate(row, room, "…")
		}
		out = append(out, side+" "+row+strings.Repeat(" ", max(0, room-ansi.StringWidth(row)))+" "+side)
	}
	out = append(out, ctaBorderStyle.Render("╰"+strings.Repeat("─", width-2)+"╯"))
	indent := strings.Repeat(" ", max(0, (inner-width)/2))
	for i := range out {
		out[i] = indent + out[i]
	}
	return out
}
