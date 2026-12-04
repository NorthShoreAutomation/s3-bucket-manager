package aws

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"sync/atomic"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials/processcreds"
)

// processDetached is set while credential_process helpers are kept off the
// terminal; see DetachCredentialProcesses.
var processDetached atomic.Bool

// detachSupported is false on Windows, where Bubble Tea reads console
// events (window resizes) only from the handle that is os.Stdin.
var detachSupported = runtime.GOOS != "windows"

// CredentialProcessError is a profile's credential_process failing while
// helpers are kept off the terminal: most often it needed input (an MFA
// code, an SSO or password prompt) that s3m cannot give it.
type CredentialProcessError struct {
	Profile string
	Err     error
}

func (e *CredentialProcessError) Error() string {
	return fmt.Sprintf("profile %q: credential_process failed without terminal input: %v", e.Profile, e.Err)
}

func (e *CredentialProcessError) Unwrap() error { return e.Err }

// DetachCredentialProcesses keeps credential_process helpers off the
// terminal from now on, for clients already built as well as new ones: a
// helper gets the null device as stdin and stderr, so one that prompts
// fails at once instead of fighting the TUI for keystrokes or drawing over
// it. Its failure is then a *CredentialProcessError.
//
// The SDK's process provider gives the helper os.Stdin and os.Stderr as
// they are when it runs it, and LoadDefaultConfig offers no way to change
// its command (processcreds.Options holds only a timeout), so os.Stdin and
// os.Stderr themselves are pointed at the null device. Call it before the
// TUI starts any request. It returns the terminal input, for the TUI to
// read, and a function that undoes the change.
//
// On Windows it does nothing and returns a nil terminal: Bubble Tea reads
// console events there (window resizes) only from the handle that is
// os.Stdin, so a helper may still prompt on the console while the TUI runs.
func DetachCredentialProcesses() (terminal *os.File, restore func(), err error) {
	if !detachSupported {
		return nil, func() {}, nil
	}
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("detach credential_process from the terminal: %w", err)
	}
	stdin, stderr := os.Stdin, os.Stderr
	os.Stdin, os.Stderr = null, null
	processDetached.Store(true)
	return stdin, func() {
		processDetached.Store(false)
		os.Stdin, os.Stderr = stdin, stderr
		_ = null.Close()
	}, nil
}

// CredentialProcessesDetached reports whether DetachCredentialProcesses
// has pointed os.Stdin and os.Stderr at the null device.
func CredentialProcessesDetached() bool { return processDetached.Load() }

// processCredentials names the profile in a credential_process failure
// while helpers are detached; otherwise it passes errors through as they
// are, so the command line reports them as before.
type processCredentials struct {
	inner   aws.CredentialsProvider
	profile string
}

func (p processCredentials) Retrieve(ctx context.Context) (aws.Credentials, error) {
	creds, err := p.inner.Retrieve(ctx)
	var failed *processcreds.ProviderError
	if err != nil && processDetached.Load() && errors.As(err, &failed) {
		return creds, &CredentialProcessError{Profile: p.profile, Err: err}
	}
	return creds, err
}

// ProviderSources reports the wrapped chain, for the SDK's user agent.
func (p processCredentials) ProviderSources() []aws.CredentialSource {
	if s, ok := p.inner.(interface{ ProviderSources() []aws.CredentialSource }); ok {
		return s.ProviderSources()
	}
	return nil
}

// withProcessErrors wraps credentials whose chain runs a credential_process
// (directly or as a role's source) so their failures name the profile.
func withProcessErrors(creds aws.CredentialsProvider, profile string) aws.CredentialsProvider {
	s, ok := creds.(interface{ ProviderSources() []aws.CredentialSource })
	if !ok || !slices.Contains(s.ProviderSources(), aws.CredentialSourceProcess) {
		return creds
	}
	return aws.NewCredentialsCache(processCredentials{inner: creds, profile: profile})
}
