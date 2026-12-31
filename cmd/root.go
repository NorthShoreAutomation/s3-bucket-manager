package cmd

import (
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/dcorbell/s3m/internal/buildinfo"
	"github.com/dcorbell/s3m/internal/tui"
)

var (
	profile string
	region  string
	bucket  string
	jsonOut bool
	debug   bool
	noProbe bool
)

// runTUI starts the terminal interface; tests replace it.
var runTUI = tui.Run

// Errors are printed once by execute, so cobra must not print them or usage.
var rootCmd = &cobra.Command{
	Use:           "s3m",
	Short:         "Manage S3 buckets, users, and permissions",
	Long:          "s3m is a TUI and CLI tool for managing AWS S3 buckets, IAM users, credentials, and public/private access.",
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		return startDashboard(cmd, isTerminal(cmd.InOrStdin()) && isTerminal(cmd.OutOrStdout()) && isTerminal(cmd.ErrOrStderr()))
	},
}

// Execute runs the command line and returns the process exit code.
func Execute() int {
	return execute(rootCmd, os.Args[1:], os.Stdout, os.Stderr)
}

// execute runs root with args. A failure prints one plain error line (plus
// usage for invocation mistakes) to stderr and returns 1.
func execute(root *cobra.Command, args []string, stdout, stderr io.Writer) int {
	markRunErrors(root)
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	cmd, err := root.ExecuteC()
	if err == nil {
		return 0
	}
	reportError(stderr, cmd, err, debug)
	return 1
}

func addPersistentFlags(root *cobra.Command) {
	root.PersistentFlags().StringVar(&profile, "profile", "", "AWS profile name (defaults to AWS_PROFILE, AWS_DEFAULT_PROFILE, then default)")
	root.PersistentFlags().StringVar(&region, "region", "", "AWS region (default: from profile or us-east-1)")
	root.PersistentFlags().StringVar(&bucket, "bucket", "", "Open directly inside this bucket, skipping the bucket list (for credentials without s3:ListAllMyBuckets)")
	root.PersistentFlags().BoolVar(&jsonOut, "json", false, "Output in JSON format")
	root.PersistentFlags().BoolVar(&debug, "debug", false, "On failure, also print the raw error")
	root.Flags().BoolVar(&noProbe, "no-probe", false, "Never send access probes (the conditional requests that check upload and delete permission)")
}

func init() {
	rootCmd.Version = buildinfo.Version
	addPersistentFlags(rootCmd)
}
