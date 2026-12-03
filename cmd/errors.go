package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/aws/smithy-go"
	"github.com/spf13/cobra"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/safetext"
)

// newClient is replaced in tests.
var newClient = awsClient.NewClient

// connect returns an AWS client for the global --profile and --region. Its
// error is returned unwrapped; reportError turns it into one plain line.
func connect(ctx context.Context) (*awsClient.Client, error) {
	return newClient(ctx, profile, region)
}

// bucketRegionFor returns --region when given, otherwise the bucket's real
// region. If that lookup fails it warns once and uses the client region.
func bucketRegionFor(ctx context.Context, client *awsClient.Client, name string, warnings io.Writer) string {
	if region != "" {
		return region
	}
	resolved, err := client.GetBucketRegion(ctx, name)
	if err == nil && resolved != "" {
		return resolved
	}
	fmt.Fprintf(warnings, "Warning: could not find the region of bucket %q; using %s.\n", name, safetext.Clean(client.Region))
	return client.Region
}

// cliError is a failure with a ready-made message and an optional hint.
// Err is the cause, shown only with --debug.
type cliError struct {
	msg  string
	hint string
	err  error
}

func (e *cliError) Error() string { return e.msg }
func (e *cliError) Unwrap() error { return e.err }

// runError marks a failure returned by a command's RunE, as opposed to an
// invocation mistake (bad flag, wrong arguments), which also gets usage.
type runError struct{ err error }

func (e *runError) Error() string { return e.err.Error() }
func (e *runError) Unwrap() error { return e.err }

const runWrapped = "s3m-run-errors"

// markRunErrors wraps every RunE in the tree so its errors are runErrors.
// It is idempotent.
func markRunErrors(c *cobra.Command) {
	if c.RunE != nil && c.Annotations[runWrapped] == "" {
		run := c.RunE
		c.RunE = func(cmd *cobra.Command, args []string) error {
			if err := run(cmd, args); err != nil {
				return &runError{err: err}
			}
			return nil
		}
		if c.Annotations == nil {
			c.Annotations = map[string]string{}
		}
		c.Annotations[runWrapped] = "1"
	}
	for _, sub := range c.Commands() {
		markRunErrors(sub)
	}
}

// reportError prints err once. Invocation mistakes are followed by usage;
// --debug adds the raw error.
//
// Error text can quote object keys, server responses and arguments, so every
// line is passed through safetext.Clean before it reaches the terminal.
func reportError(w io.Writer, cmd *cobra.Command, err error, withDebug bool) {
	line := func(prefix, text string) { fmt.Fprintln(w, prefix+safetext.Clean(text)) }
	var run *runError
	if !errors.As(err, &run) {
		line("Error: ", err.Error())
		if cmd != nil {
			fmt.Fprintln(w)
			fmt.Fprint(w, cmd.UsageString())
		}
		return
	}
	cause := run.err
	var hint string
	var plain *cliError
	if errors.As(cause, &plain) {
		line("Error: ", plain.msg)
		hint = plain.hint
		if plain.err != nil {
			cause = plain.err
		}
	} else {
		line("Error: ", cliMessage(cause))
	}
	if hint != "" {
		line("Hint: ", hint)
	}
	if withDebug {
		line("Debug: ", cause.Error())
		if isAWSError(cause) {
			f := awsClient.Explain(cause)
			line("Debug: ", fmt.Sprintf("kind=%s service=%s op=%s code=%s action=%s", f.Kind, f.Service, f.Op, f.Code, f.Action))
		}
	}
}

// cliMessage is awsClient.Message worded for a command line. Errors that did
// not come from AWS are printed as they are.
func cliMessage(err error) string {
	var user *awsClient.PartialUserCreationError
	if errors.As(err, &user) {
		return fmt.Sprintf("User %q was already created; %s failed: %s Review this user in IAM before retrying. No automatic deletion was performed.",
			user.Username, user.Step, cliMessage(user.Err))
	}
	var created *awsClient.PartialBucketCreationError
	if errors.As(err, &created) {
		return fmt.Sprintf("Bucket %q was created but public access setup failed: %s Inspect this bucket before retrying.",
			created.Bucket, cliMessage(created.Err))
	}
	var notManaged *awsClient.NotManagedUserError
	if errors.As(err, &notManaged) {
		if notManaged.Err == nil {
			return notManaged.Summary()
		}
		return fmt.Sprintf("Could not confirm that user %q is managed by s3m, so nothing was changed: %s",
			notManaged.Username, cliMessage(notManaged.Err))
	}
	if !isAWSError(err) {
		return err.Error()
	}
	if f := awsClient.Explain(err); f != nil && f.Kind == awsClient.KindWrongRegion {
		if region := awsClient.WrongRegion(err); region != "" {
			return "Bucket is in another region; reopen with --region " + region + "."
		}
		return "Bucket is in another region; reopen with the bucket's --region."
	}
	msg := withContext(err)
	// Message is shared with the TUI, where r retries.
	if base, ok := strings.CutSuffix(msg, " and press r."); ok {
		msg = base + " and retry."
	}
	return msg
}

// withContext is awsClient.Message(err) with the context s3m wrapped around
// the AWS failure, such as which step stopped or what was left changed.
func withContext(err error) string {
	leaf := awsLeaf(err)
	text, raw := err.Error(), leaf.Error()
	if text == raw {
		return awsClient.Message(err)
	}
	msg := awsClient.Message(leaf)
	i := strings.Index(text, raw)
	if i < 0 {
		return scrubLine(text)
	}
	rest := oneLine(text[i+len(raw):])
	if strings.HasSuffix(msg, ".") {
		rest = strings.TrimPrefix(rest, ".")
	}
	return scrubLine(dropRestated(text[:i]) + msg + rest)
}

// restated is a "could not <do something>: " clause. It only restates the
// failed operation, which the message already names, so it is not kept.
var restated = regexp.MustCompile(`(?i)(^|: )could not (?:[^:"]|"(?:[^"\\]|\\.)*")*: `)

func dropRestated(prefix string) string {
	for {
		next := restated.ReplaceAllString(prefix, "$1")
		if next == prefix {
			return prefix
		}
		prefix = next
	}
}

// awsLeaf is the outermost AWS error in err's chain.
func awsLeaf(err error) error {
	var failure *awsClient.Failure
	var op *smithy.OperationError
	var api smithy.APIError
	switch {
	case errors.As(err, &failure):
		return failure
	case errors.As(err, &op):
		return op
	case errors.As(err, &api):
		return api
	}
	return err
}

var (
	idPattern      = regexp.MustCompile(`(RequestID|HostID): [^,]*,? ?`)
	arnPattern     = regexp.MustCompile(`"?arn:aws[a-zA-Z-]*:\S*`)
	accountPattern = regexp.MustCompile(`\b\d{12}\b`)
	noisePattern   = regexp.MustCompile(`operation error [^:,]+: [^,]+, |https? response error StatusCode: \d+, |api error [^:]*: `)
	spacePattern   = regexp.MustCompile(`\s+`)
)

func oneLine(s string) string { return spacePattern.ReplaceAllString(s, " ") }

// scrubLine removes SDK noise, request IDs, ARNs and account IDs and
// collapses s to one line.
func scrubLine(s string) string {
	s = noisePattern.ReplaceAllString(s, "")
	s = idPattern.ReplaceAllString(s, "")
	s = arnPattern.ReplaceAllString(s, "<resource>")
	s = accountPattern.ReplaceAllString(s, "<account>")
	return strings.TrimSpace(oneLine(s))
}

func isAWSError(err error) bool {
	var op *smithy.OperationError
	var api smithy.APIError
	var failure *awsClient.Failure
	return errors.As(err, &op) || errors.As(err, &api) || errors.As(err, &failure)
}

// awsErrorCode returns the AWS error code behind err, or "".
func awsErrorCode(err error) string {
	var api smithy.APIError
	if errors.As(err, &api) {
		return api.ErrorCode()
	}
	return ""
}
