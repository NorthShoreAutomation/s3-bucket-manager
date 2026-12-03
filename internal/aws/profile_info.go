package aws

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials/ssocreds"
)

// Profile kinds, as the profile dialog shows them.
const (
	ProfileIAMUser = "IAM user"
	ProfileRole    = "role"
	ProfileSSO     = "SSO"
	ProfileProcess = "process"
	ProfileWeb     = "web identity"
)

// ProfileInfo is what s3m shows about a profile before signing in: its kind
// and region. It holds no key values.
type ProfileInfo struct {
	Kind   string
	Region string
	// CredentialProcess profiles run an external command, which may prompt;
	// s3m signs in to them only when they are focused.
	CredentialProcess bool
	// NeedsMFA profiles assume a role with an MFA device; s3m cannot prompt
	// for the code, so it does not try to sign in to them in the background.
	NeedsMFA bool
}

// ErrProfileNotFound is LoadProfileInfo's error for a profile that is not
// in the shared files: unlike an unreadable file, nothing configured there
// can run when signing in to it.
var ErrProfileNotFound = errors.New("profile not in the shared config")

// LoadProfileInfo reads a profile's kind and region with the SDK's shared
// config loader. The loader parses the whole profile, but only the kind and
// region leave this function: no key value is kept or returned.
func LoadProfileInfo(ctx context.Context, profile string) (ProfileInfo, error) {
	configPath, credentialsPath, err := sharedFilePaths()
	if err != nil {
		return ProfileInfo{}, err
	}
	cfg, err := config.LoadSharedConfigProfile(ctx, profile, func(o *config.LoadSharedConfigOptions) {
		// The same files the SDK reads at sign-in, honouring AWS_CONFIG_FILE
		// and AWS_SHARED_CREDENTIALS_FILE.
		o.ConfigFiles = []string{configPath}
		o.CredentialsFiles = []string{credentialsPath}
	})
	var missing config.SharedConfigProfileNotExistError
	if errors.As(err, &missing) {
		return ProfileInfo{}, fmt.Errorf("%w: %w", ErrProfileNotFound, err)
	}
	if err != nil {
		return ProfileInfo{}, err
	}
	info := ProfileInfo{Region: cfg.Region, NeedsMFA: cfg.MFASerial != ""}
	switch {
	case cfg.SSOSessionName != "" || cfg.SSOStartURL != "" || cfg.SSOAccountID != "":
		info.Kind = ProfileSSO
	case cfg.RoleARN != "" && cfg.WebIdentityTokenFile != "":
		info.Kind = ProfileWeb
	case cfg.RoleARN != "":
		info.Kind = ProfileRole
	case cfg.CredentialProcess != "":
		info.Kind = ProfileProcess
	case cfg.Credentials.HasKeys():
		info.Kind = ProfileIAMUser
	}
	// A role's source_profile chain is loaded into cfg.Source, and the SDK
	// clears the role profile's own credential options. Signing in runs
	// every link, so a credential_process anywhere on the chain counts, and
	// so does an mfa_serial on any role the chain assumes.
	for link := &cfg; link != nil; link = link.Source {
		info.CredentialProcess = info.CredentialProcess || link.CredentialProcess != ""
		info.NeedsMFA = info.NeedsMFA || (link.MFASerial != "" && link.RoleARN != "")
	}
	return info, nil
}

// ProfileFailureReason is a short plain reason why signing in to a profile
// failed, or "" when the failure is not one of the common ones.
func ProfileFailureReason(err error) string {
	if err == nil {
		return ""
	}
	var token *ssocreds.InvalidTokenError
	if errors.As(err, &token) {
		return "SSO session expired"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timed out"
	}
	switch code := Explain(err).Code; {
	case invalidKeyCodes[code]:
		return "invalid key"
	case expiredCodes[code]:
		return "session expired"
	}
	text := strings.ToLower(err.Error())
	switch {
	case strings.Contains(text, "sso") && (strings.Contains(text, "expired") || strings.Contains(text, "token")):
		return "SSO session expired"
	case strings.Contains(text, "mfa") || strings.Contains(text, "assumeroletokenprovider"):
		return "needs MFA"
	case strings.Contains(text, "no ec2 imds role found"), strings.Contains(text, "no valid credential"),
		strings.Contains(text, "failed to retrieve credentials"), strings.Contains(text, "static credentials are empty"):
		return "no credentials"
	}
	return ""
}
