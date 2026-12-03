package tui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/errtext"
)

// retryHint completes error sentences such as "Wait and press r.".
const retryHint = "press r"

// annotatedError adds s3m's own context to a failure, such as how much of a
// delete completed before it stopped. errorLine keeps the context and
// replaces the cause with its plain message.
type annotatedError struct {
	prefix, suffix string
	err            error
}

func (e *annotatedError) Error() string { return e.prefix + e.err.Error() + e.suffix }
func (e *annotatedError) Unwrap() error { return e.err }

// errorLine returns one plain line for err, for status bars and dialogs:
// errtext.Line with the TUI's retry key. It never includes request IDs,
// host IDs, ARNs or account IDs.
//
// Error text can quote object keys and server messages, so the line is
// passed through clean.
func errorLine(err error) string { return clean(plainErrorLine(err)) }

func plainErrorLine(err error) string { return errtext.Line(err, retryHint) }

// awsMessage is the short plain message for the AWS failure behind err.
func awsMessage(err error) string { return errtext.Message(err, retryHint) }

// policyUnreadableNote explains a denied bucket policy read without the raw error.
func policyUnreadableNote(err error) string { return errtext.PolicyUnreadable(err) }

// deniedListBuckets reports whether err is a denied s3:ListAllMyBuckets.
func deniedListBuckets(err error) bool {
	f := awsClient.Explain(err)
	return f != nil && f.Kind == awsClient.KindDenied && f.Op == "ListBuckets"
}

// Every failure reaches the screen through errorStatus (one status line)
// or errorLines (a block in a panel or popup body). A denial is a
// permission notice; anything else is a red "Error: <line>" with the
// details key when there are details to open.

// errorStatus renders "Error: <line>  <key> details" in at most width
// columns, shortening the line so the dim details hint stays visible. A
// plainError has no details, so no hint.
func errorStatus(err error, key string, width int) string {
	hint := ""
	if hasDetails(err) {
		hint = detailsHint(key)
	}
	line := "Error: " + clean(shownLine(err))
	if width > 0 {
		line = truncate(line, max(10, width-ansi.StringWidth(hint)))
	}
	return errorStyle.Render(line) + hint
}

// errorLines is the one rendering of a failure inside width columns: the
// permission notice for a denial, else "Error: <line>" wrapped, the
// details hint after it when there are details, then means (what the
// failure means for the user; optional).
func errorLines(err error, means string, width int, key string) []string {
	if err == nil {
		return nil
	}
	if isDenial(err) {
		return denialNotice(err, means, width, key)
	}
	var out []string
	for _, line := range strings.Split(wrapPopupText("Error: "+clean(shownLine(err)), width), "\n") {
		out = append(out, errorStyle.Render(line))
	}
	if hasDetails(err) {
		hint := detailsHint(key)
		if last := len(out) - 1; ansi.StringWidth(out[last])+ansi.StringWidth(hint) <= width {
			out[last] += hint
		} else {
			out = append(out, helpStyle.Render(key+" details"))
		}
	}
	if means != "" {
		out = append(out, means)
	}
	return out
}

// denialNotice is the permission notice for a denied err in width
// columns, with key opening its details, or nil when err is not a denial.
func denialNotice(err error, means string, width int, key string) []string {
	if !isDenial(err) {
		return nil
	}
	return noticeLinesHint(noticeTitle, denialLines(unreword(err), means), width, key)
}

// sentence ends line with a full stop so another sentence can follow.
func sentence(line string) string { return errtext.Sentence(line) }
