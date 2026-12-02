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
)

const noticeTitle = "Not permitted"

// noticeBox draws a rounded box in the error colour, exactly width columns
// wide, with title in the top border and lines wrapped (never truncated)
// inside one column of padding. The first line is bold.
func noticeBox(title string, lines []string, width int) string {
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
	out = append(out, noticeBorderStyle.Render("╰"+strings.Repeat("─", width-2)+"╯"))
	return strings.Join(out, "\n")
}

// noticeLines is noticeBox split into lines, for panel bodies.
func noticeLines(title string, lines []string, width int) []string {
	return strings.Split(noticeBox(title, lines, width), "\n")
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
