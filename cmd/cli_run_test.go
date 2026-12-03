package cmd

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// cliRun is one command-line invocation in a test.
type cliRun struct {
	// s3 backs a client in us-east-1 with an account ID, so tests can check
	// that the ID never reaches the output. Ignored when client is set.
	s3     awsClient.S3API
	client *awsClient.Client
	// connectErr is returned by connect instead of a client.
	connectErr error
	stdin      string
}

// runCmd executes args against a fresh root wired like the real one, with
// AWS replaced by run's client. Without a client, connecting fails the
// test. It returns the exit code and the captured output.
func runCmd(t *testing.T, run cliRun, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	resetCLIGlobals()
	client := run.client
	if client == nil && run.s3 != nil {
		client = &awsClient.Client{S3: run.s3, Region: "us-east-1", Account: "123456789012"}
	}
	prev := newClient
	newClient = func(context.Context, string, string) (*awsClient.Client, error) {
		if run.connectErr != nil {
			return nil, run.connectErr
		}
		if client == nil {
			t.Fatalf("%v: must not connect to AWS", args)
		}
		return client, nil
	}
	t.Cleanup(func() { newClient = prev; resetCLIGlobals() })

	root := newTestRoot()
	root.SetIn(strings.NewReader(run.stdin))
	var out, errOut bytes.Buffer
	code = execute(root, args, &out, &errOut)
	return code, out.String(), errOut.String()
}

// newTestRoot is a root command with the real persistent flags and every
// subcommand.
func newTestRoot() *cobra.Command {
	root := &cobra.Command{Use: "s3m", SilenceUsage: true, SilenceErrors: true}
	addPersistentFlags(root)
	root.AddCommand(bucketCmd, accessCmd, userCmd, httpCopyCmd)
	return root
}

// resetCLIGlobals puts every flag of every command back to its default, so
// no flag value leaks from one test into the next.
func resetCLIGlobals() {
	reset := func(fs *pflag.FlagSet) {
		fs.VisitAll(func(f *pflag.Flag) {
			_ = f.Value.Set(f.DefValue)
			f.Changed = false
		})
	}
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		reset(c.Flags())
		reset(c.PersistentFlags())
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	for _, c := range []*cobra.Command{rootCmd, bucketCmd, accessCmd, userCmd, httpCopyCmd} {
		walk(c)
	}
}

func TestResetCLIGlobalsCoversEveryFlag(t *testing.T) {
	root := newTestRoot()
	var flags []*pflag.Flag
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		c.Flags().VisitAll(func(f *pflag.Flag) { flags = append(flags, f) })
		c.PersistentFlags().VisitAll(func(f *pflag.Flag) { flags = append(flags, f) })
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
	for _, f := range flags {
		value := "1"
		if f.Value.Type() == "bool" {
			value = "true"
		}
		if err := f.Value.Set(value); err != nil {
			t.Fatalf("--%s: %v", f.Name, err)
		}
	}
	resetCLIGlobals()
	for _, f := range flags {
		if f.Value.String() != f.DefValue {
			t.Errorf("--%s left at %q, want %q", f.Name, f.Value.String(), f.DefValue)
		}
	}
	if userPermission != "read-write-delete" || accessPublic || httpCopyPartSize != "0" {
		t.Fatal("globals were not reset")
	}
}
