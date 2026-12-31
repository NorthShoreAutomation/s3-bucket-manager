package cmd

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"

	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/errtext"
	"github.com/dcorbell/s3m/internal/safetext"
	"github.com/dcorbell/s3m/internal/tui"
)

func isTerminal(stream any) bool {
	f, ok := stream.(*os.File)
	return ok && term.IsTerminal(f.Fd())
}

// Only show a copyable command when the profile is a plain shell word.
var plainProfile = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@+-]*$`)

func loginHint(name string) string {
	if plainProfile.MatchString(name) && errtext.ScrubIDs(name) == name {
		return "AWS SSO sign-in required. Run aws sso login --profile " + name + " and try again."
	}
	return "AWS SSO sign-in required. Run aws sso login with the SSO profile and try again."
}

// Only startup may ask for browser sign-in. Never replay a subcommand or
// prompt from a background profile check while Bubble Tea owns the terminal.
func startDashboard(cmd *cobra.Command, interactive bool) error {
	selected := profile
	if interactive && !jsonOut && selected == "" && os.Getenv("AWS_PROFILE") == "" && os.Getenv("AWS_DEFAULT_PROFILE") == "" {
		name, proceed, err := tui.PickProfile(cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout(), region)
		if err != nil || !proceed {
			return err
		}
		selected = name
	}
	err := runTUI(selected, region, bucket, noProbe)
	var login *awsClient.SSOLoginRequired
	if !interactive || jsonOut || !errors.As(err, &login) {
		return err
	}

	name := safetext.Clean(errtext.ScrubIDs(login.Profile))
	question := fmt.Sprintf("AWS SSO sign-in required for profile %q. Open your browser? [y/N] ", name)
	if !askYesNo(cmd.InOrStdin(), cmd.ErrOrStderr(), question) {
		return err
	}

	signIn := exec.CommandContext(cmd.Context(), "aws", "sso", "login", "--profile", login.Profile)
	signIn.Stdin = cmd.InOrStdin()
	signIn.Stdout = cmd.OutOrStdout()
	signIn.Stderr = cmd.ErrOrStderr()
	if err := signIn.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return errors.New("AWS CLI not found. Install AWS CLI v2 and try again")
		}
		return fmt.Errorf("AWS SSO sign-in failed: %w", err)
	}
	return runTUI(selected, region, bucket, noProbe)
}
