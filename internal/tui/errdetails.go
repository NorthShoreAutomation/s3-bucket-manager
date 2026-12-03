package tui

import (
	"errors"
	"fmt"
	"strings"

	"github.com/atotto/clipboard"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// The error details view explains one error on request (the ! key): what
// happened, why, what the user can do, then the technical facts for a
// ticket. Request and host IDs, ARNs and the full message appear only
// here, never on a normal screen.

// copyDetails puts the plain details on the clipboard; tests replace it.
var copyDetails = clipboard.WriteAll

var warnBorderStyle = lipgloss.NewStyle().Foreground(colorWarningTxt)

// detailsMaxWidth is the widest the details box grows.
const detailsMaxWidth = 96

// detailBlock is one section of the details: plain text lines, bullets, or
// label/value rows.
type detailBlock struct {
	title   string
	lines   []string
	bullets []string
	rows    []kv
	dim     bool
}

// detailBlocks builds the sections for err. Every external string is
// cleaned.
func detailBlocks(err error) []detailBlock {
	f := awsClient.Explain(err)
	kind := awsClient.KindOther
	if f != nil {
		kind = f.Kind
	}
	blocks := []detailBlock{{title: "What happened", lines: []string{errorLine(err)}}}
	if why := detailsWhy(f); why != "" {
		blocks = append(blocks, detailBlock{title: "Why", lines: []string{why}})
	}
	blocks = append(blocks, detailBlock{title: "What you can do", bullets: detailsActions(kind, f, err)})
	if rows := detailsTechnical(f, err); len(rows) > 0 {
		blocks = append(blocks, detailBlock{title: "Technical", rows: rows})
	}
	return append(blocks, detailBlock{title: "Full message", lines: []string{clean(err.Error())}, dim: true})
}

// detailsWhy is the cause in plain words, when the classification knows it.
func detailsWhy(f *awsClient.Failure) string {
	if f == nil {
		return ""
	}
	action := clean(f.Action)
	switch f.Kind {
	case awsClient.KindDenied:
		switch f.Reason {
		case "explicit deny":
			return "A policy explicitly denies " + action + "."
		case "service control policy":
			return "An organisation service control policy blocks " + action + "."
		case "permissions boundary":
			return "The key's permissions boundary does not allow " + action + "."
		case "Block Public Access":
			return "Block Public Access settings on the bucket or account prevent this."
		}
		if action != "" {
			return "No identity-based policy allows " + action + " here."
		}
		return "No policy allows this request."
	case awsClient.KindCredentials:
		return "AWS did not accept the credentials: the key is invalid, or the session has expired."
	case awsClient.KindWrongRegion:
		return "The request went to a region the bucket is not in."
	case awsClient.KindThrottled:
		return "AWS is limiting the rate of requests."
	case awsClient.KindPrecondition:
		return "The object no longer matches what was reviewed."
	}
	return ""
}

// actionLevels names the s3m access level that includes an S3 action.
var actionLevels = map[string]string{
	"s3:ListBucket": "Read", "s3:GetObject": "Read",
	"s3:PutObject": "Read + Write", "s3:AbortMultipartUpload": "Read + Write",
	"s3:DeleteObject": "Read + Write + Delete",
}

// detailsActions is what the user can do about err, by kind. It names keys,
// never CLI flags or commands.
func detailsActions(kind awsClient.Kind, f *awsClient.Failure, err error) []string {
	switch kind {
	case awsClient.KindDenied:
		ask := "Ask an admin to allow this request."
		if f != nil && f.Action != "" {
			ask = "Ask an admin to allow " + clean(f.Action)
			if level := actionLevels[f.Action]; level != "" {
				ask += " (" + level + ")"
			}
			if bucket := resourceBucket(f.Resource); bucket != "" {
				ask += " on " + clean(bucket)
			}
			ask += "."
		}
		return []string{ask, "Or switch to a profile that can (p)."}
	case awsClient.KindCredentials:
		return []string{"Switch to another profile (p).", "Or renew the SSO session or replace the key, then press r."}
	case awsClient.KindWrongRegion:
		where := "a different region"
		if region := awsClient.WrongRegion(err); region != "" {
			where = clean(region)
		}
		return []string{"This bucket is in " + where + ". Go back and open it again from the bucket list."}
	case awsClient.KindThrottled:
		return []string{"Wait a moment, then press r."}
	case awsClient.KindPrecondition:
		return []string{"The object changed since you looked: press r to refresh, then review again."}
	}
	return []string{"Check your network connection, then press r."}
}

// resourceBucket is the bucket named by an S3 ARN, if any.
func resourceBucket(resource string) string {
	rest, ok := strings.CutPrefix(resource, "arn:aws:s3:::")
	if !ok {
		return ""
	}
	bucket, _, _ := strings.Cut(rest, "/")
	return bucket
}

// detailsTechnical is the label/value rows for a ticket; empty values are
// left out.
func detailsTechnical(f *awsClient.Failure, err error) []kv {
	var rows []kv
	add := func(label, value string) {
		if value = clean(value); value != "" {
			rows = append(rows, kv{label, value})
		}
	}
	if f != nil {
		add("Service", f.Service)
		add("Operation", f.Op)
		add("Action", f.Action)
		add("Resource", f.Resource)
	}
	code := ""
	if f != nil {
		code = clean(f.Code)
	}
	var status interface{ HTTPStatusCode() int }
	if errors.As(err, &status) && status.HTTPStatusCode() > 0 {
		if code != "" {
			code += "   "
		}
		code += fmt.Sprintf("(HTTP %d)", status.HTTPStatusCode())
	}
	add("Code", code)
	var request interface{ ServiceRequestID() string }
	if errors.As(err, &request) {
		add("Request ID", request.ServiceRequestID())
	}
	var host interface{ ServiceHostID() string }
	if errors.As(err, &host) {
		add("Host ID", host.ServiceHostID())
	}
	return rows
}

// detailLines lays the blocks out in width columns, styled or plain.
func detailLines(blocks []detailBlock, width int, styled bool) []string {
	style := func(s lipgloss.Style, text string) string {
		if styled {
			return s.Render(text)
		}
		return text
	}
	wrapIndented := func(text, first, rest string) []string {
		var out []string
		for i, line := range strings.Split(wrapWords(text, max(1, width-ansi.StringWidth(first))), "\n") {
			if i == 0 {
				out = append(out, first+line)
			} else {
				out = append(out, rest+line)
			}
		}
		return out
	}
	var out []string
	for i, b := range blocks {
		if i > 0 {
			out = append(out, "")
		}
		title := strings.ToUpper(b.title)
		out = append(out, style(sectionStyle, title))
		for _, line := range b.lines {
			for _, w := range wrapIndented(line, "  ", "  ") {
				if b.dim {
					w = "  " + style(dimStyle, strings.TrimPrefix(w, "  "))
				}
				out = append(out, w)
			}
		}
		for _, bullet := range b.bullets {
			out = append(out, wrapIndented(bullet, "  • ", "    ")...)
		}
		labelWidth := 0
		for _, r := range b.rows {
			labelWidth = max(labelWidth, ansi.StringWidth(r.label))
		}
		for _, r := range b.rows {
			lead := "  " + pad(r.label, labelWidth) + "  "
			value := r.value
			wrapped := wrapIndented(value, lead, strings.Repeat(" ", ansi.StringWidth(lead)))
			for j, w := range wrapped {
				if !styled {
					out = append(out, w)
					continue
				}
				text := strings.TrimPrefix(w, strings.Repeat(" ", ansi.StringWidth(lead)))
				if j == 0 {
					text = strings.TrimPrefix(w, lead)
				}
				valueStyle := lipgloss.NewStyle()
				if r.label == "Action" {
					valueStyle = accentStyle
				}
				head := strings.Repeat(" ", ansi.StringWidth(lead))
				if j == 0 {
					head = "  " + dimStyle.Render(pad(r.label, labelWidth)) + "  "
				}
				out = append(out, head+valueStyle.Render(text))
			}
		}
	}
	return out
}

// errorDetails is the plain-text details of err, as copied to the clipboard.
func errorDetails(err error) string {
	if err == nil {
		return ""
	}
	return strings.Join(detailLines(detailBlocks(err), 76, false), "\n")
}

// errorDetailsView is the open details of one error.
type errorDetailsView struct {
	err    error
	offset int
	note   string
	rows   int // body rows at the last render, for paging
}

func newErrorDetails(err error) *errorDetailsView { return &errorDetailsView{err: err, rows: 8} }

// update handles a key; it reports true when the view closes.
func (v *errorDetailsView) update(k tea.KeyMsg) bool {
	page := max(1, v.rows-1)
	switch k.String() {
	case "esc", "q", "enter":
		return true
	case "up", "k":
		v.offset = max(0, v.offset-1)
	case "down", "j":
		v.offset++
	case "pgup":
		v.offset = max(0, v.offset-page)
	case "pgdown", " ":
		v.offset += page
	case "c":
		v.note = "Copied error details."
		if err := copyDetails(errorDetails(v.err)); err != nil {
			v.note = "Couldn't copy to the clipboard."
		}
	}
	return false
}

// borderStyle is red for errors, amber for throttling and preconditions.
func (v *errorDetailsView) borderStyle() lipgloss.Style {
	if f := awsClient.Explain(v.err); f != nil && (f.Kind == awsClient.KindThrottled || f.Kind == awsClient.KindPrecondition) {
		return warnBorderStyle
	}
	return noticeBorderStyle
}

// render draws the details centred over base in a rounded box that fits
// width x height, scrolled by the offset.
func (v *errorDetailsView) render(base string, width, height int) string {
	// A margin keeps the panel's own border visible around the box.
	dw := max(20, min(width-4, detailsMaxWidth))
	inner := dw - 4
	lines := detailLines(detailBlocks(v.err), inner, true)
	border := v.borderStyle()
	room := height - 4
	rows := max(1, min(len(lines), room))
	if v.note != "" {
		rows = max(1, min(len(lines)+2, room)-2)
	}
	v.rows = rows
	v.offset = max(0, min(v.offset, len(lines)-rows))
	side := border.Render("│")
	row := func(text string) string {
		return side + " " + text + strings.Repeat(" ", max(0, inner-ansi.StringWidth(text))) + " " + side
	}
	title := "Error details"
	out := []string{border.Render("╭─┤ ") + errorStyle.Render(title) + border.Render(" ├"+strings.Repeat("─", max(0, dw-ansi.StringWidth(title)-7))+"╮")}
	for _, line := range lines[v.offset : v.offset+rows] {
		out = append(out, row(ansi.Truncate(line, inner, "")))
	}
	if v.note != "" {
		out = append(out, row(""), row(successStyle.Render(v.note)))
	}
	hints := []keyHint{{"c", "copy"}, {"↑/↓", "scroll"}, {"Esc", "close"}}
	if len(lines) <= rows {
		hints = []keyHint{{"c", "copy"}, {"Esc", "close"}}
	}
	middle := renderDotHints(fitHints(hints, dw-4, true), border)
	out = append(out, border.Render("╰─")+middle+border.Render(strings.Repeat("─", max(0, dw-3-ansi.StringWidth(middle)))+"╯"))
	return overlay(base, strings.Join(out, "\n"), width, height)
}

// renderDotHints joins hints with " · " for a box border.
func renderDotHints(hints []keyHint, border lipgloss.Style) string {
	parts := make([]string, len(hints))
	for i, h := range hints {
		parts[i] = accentStyle.Render(h.key) + " " + helpStyle.Render(h.label)
	}
	return " " + strings.Join(parts, border.Render(" · ")) + " "
}

// detailsHint is the dim trailing "! details" after a one-line error.
func detailsHint(key string) string { return helpStyle.Render("  " + key + " details") }
