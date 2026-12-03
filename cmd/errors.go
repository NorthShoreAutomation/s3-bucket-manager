package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/aws/smithy-go"
	"github.com/spf13/cobra"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/errtext"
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
		if errtext.IsAWS(cause) {
			f := awsClient.Explain(cause)
			line("Debug: ", fmt.Sprintf("kind=%s service=%s op=%s code=%s action=%s", f.Kind, f.Service, f.Op, f.Code, f.Action))
		}
	}
}

// cliMessage is errtext.Line worded for a command line, plus the --region
// hint for a bucket in another region.
func cliMessage(err error) string {
	if errtext.IsAWS(err) && awsClient.Explain(err).Kind == awsClient.KindWrongRegion {
		if region := awsClient.WrongRegion(err); region != "" {
			return "Bucket is in another region; reopen with --region " + region + "."
		}
		return "Bucket is in another region; reopen with the bucket's --region."
	}
	return errtext.Line(err, "retry")
}

// awsErrorCode returns the AWS error code behind err, or "".
func awsErrorCode(err error) string {
	var api smithy.APIError
	if errors.As(err, &api) {
		return api.ErrorCode()
	}
	return ""
}
