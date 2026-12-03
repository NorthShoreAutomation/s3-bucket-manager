package tui

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/aws/smithy-go"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// annotatedError adds s3m's own context to a failure, such as how much of a
// delete completed before it stopped. errorLine keeps the context and
// replaces the cause with its plain message.
type annotatedError struct {
	prefix, suffix string
	err            error
}

func (e *annotatedError) Error() string { return e.prefix + e.err.Error() + e.suffix }
func (e *annotatedError) Unwrap() error { return e.err }

// summarized is implemented by errors whose text is already one plain line,
// such as the IAM per-user read summaries.
type summarized interface{ Summary() string }

// errorLine returns one plain line for err, for status bars and dialogs.
// s3m's own typed errors keep their summary (step, completed parts) with the
// plain message of their cause. It never includes request IDs, host IDs,
// ARNs or account IDs.
//
// Error text can quote object keys and server messages, so the line is
// passed through clean.
func errorLine(err error) string { return clean(plainErrorLine(err)) }

func plainErrorLine(err error) string {
	if err == nil {
		return ""
	}
	var annotated *annotatedError
	if errors.As(err, &annotated) {
		return annotated.prefix + plainErrorLine(annotated.err) + annotated.suffix
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		var parts []string
		for _, e := range joined.Unwrap() {
			if line := plainErrorLine(e); line != "" {
				parts = append(parts, line)
			}
		}
		return strings.Join(parts, "; ")
	}
	var deletion *awsClient.PartialUserDeletionError
	if errors.As(err, &deletion) {
		completed := "nothing"
		if len(deletion.Completed) > 0 {
			completed = strings.Join(deletion.Completed, ", ")
		}
		return scrub(fmt.Sprintf("Deleting user %q stopped at %s: %s Completed: %s. The user still exists.",
			deletion.Username, deletion.Step, sentence(plainErrorLine(deletion.Err)), completed))
	}
	var creation *awsClient.PartialUserCreationError
	if errors.As(err, &creation) {
		return scrub(fmt.Sprintf("User %q was created; %s failed: %s Review it in IAM before retrying.",
			creation.Username, creation.Step, sentence(plainErrorLine(creation.Err))))
	}
	var bucket *awsClient.PartialBucketCreationError
	if errors.As(err, &bucket) {
		return scrub(fmt.Sprintf("Bucket %q was created but public access setup failed: %s Inspect it before retrying.",
			bucket.Bucket, sentence(plainErrorLine(bucket.Err))))
	}
	var summary summarized
	if errors.As(err, &summary) {
		return scrub(summary.Summary())
	}
	if errors.Is(err, awsClient.ErrPolicyUnreadable) {
		return policyUnreadableNote(err) + "."
	}
	if errors.Is(err, awsClient.ErrDestinationUnverifiable) {
		return "Can't check the destination: " + awsClient.Message(err)
	}
	if !isAWSError(err) {
		return scrub(err.Error())
	}
	return awsClient.Message(err)
}

// sentence ends line with a full stop so another sentence can follow.
func sentence(line string) string {
	if line == "" || strings.HasSuffix(line, ".") || strings.HasSuffix(line, "...") {
		return line
	}
	return line + "."
}

var (
	scrubARN     = regexp.MustCompile(`"?arn:aws[a-zA-Z-]*:\S*`)
	scrubAccount = regexp.MustCompile(`\b\d{12}\b`)
	scrubIDs     = regexp.MustCompile(`(RequestID|HostID): [^,]*,? ?`)
)

// scrub collapses text to one line and removes identifiers. It is applied
// to text that did not come from awsClient.Message.
func scrub(text string) string {
	text = scrubIDs.ReplaceAllString(text, "")
	text = scrubARN.ReplaceAllString(text, "<resource>")
	text = scrubAccount.ReplaceAllString(text, "<account>")
	return strings.Join(strings.Fields(text), " ")
}

func isAWSError(err error) bool {
	var op *smithy.OperationError
	var api smithy.APIError
	var failure *awsClient.Failure
	return errors.As(err, &op) || errors.As(err, &api) || errors.As(err, &failure)
}

// errorDetails is the full raw error and its classification, shown on
// request in a details dialog.
func errorDetails(err error) string {
	if err == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("Summary\n" + errorLine(err) + "\n\nFull error\n" + clean(err.Error()) + "\n")
	if isAWSError(err) {
		f := awsClient.Explain(err)
		b.WriteString("\nClassification\n")
		for _, field := range [][2]string{
			{"Kind", f.Kind.String()}, {"Service", f.Service}, {"Op", f.Op},
			{"Action", f.Action}, {"Reason", f.Reason}, {"Code", f.Code},
		} {
			value := field[1]
			if value == "" {
				value = "-"
			}
			b.WriteString(field[0] + ": " + clean(value) + "\n")
		}
	}
	b.WriteString("\nError chain\n")
	writeChain(&b, err, 0)
	return strings.TrimRight(b.String(), "\n")
}

func writeChain(b *strings.Builder, err error, depth int) {
	for err != nil && depth < 32 {
		fmt.Fprintf(b, "%s%T\n", strings.Repeat("  ", depth), err)
		if joined, ok := err.(interface{ Unwrap() []error }); ok {
			for _, e := range joined.Unwrap() {
				writeChain(b, e, depth+1)
			}
			return
		}
		err = errors.Unwrap(err)
		depth++
	}
}

// deniedListBuckets reports whether err is a denied s3:ListAllMyBuckets.
func deniedListBuckets(err error) bool {
	f := awsClient.Explain(err)
	return f != nil && f.Kind == awsClient.KindDenied && f.Op == "ListBuckets"
}

// errorStatus renders "Error: <line>  <key>: Details" in at most width
// columns, shortening the line so the details hint stays visible.
func errorStatus(err error, detailsKey string, width int) string {
	hint := "  " + detailsKey + ": Details"
	line := "Error: " + errorLine(err)
	if width > 0 {
		line = truncate(line, max(10, width-len(hint)))
	}
	return errorStyle.Render(line) + helpStyle.Render(hint)
}
