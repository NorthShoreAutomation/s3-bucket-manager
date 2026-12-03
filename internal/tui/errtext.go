package tui

import (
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

// errorStatus renders "Error: <line>  <key> details" in at most width
// columns, shortening the line so the dim details hint stays visible.
func errorStatus(err error, detailsKey string, width int) string {
	hint := detailsHint(detailsKey)
	line := "Error: " + errorLine(err)
	if width > 0 {
		line = truncate(line, max(10, width-ansi.StringWidth(hint)))
	}
	return errorStyle.Render(line) + hint
}

// sentence ends line with a full stop so another sentence can follow.
func sentence(line string) string { return errtext.Sentence(line) }
