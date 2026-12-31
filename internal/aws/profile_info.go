package aws

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"strings"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials/ssocreds"
	sso "github.com/aws/aws-sdk-go-v2/service/sso/types"
	ssooidc "github.com/aws/aws-sdk-go-v2/service/ssooidc/types"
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

func loadSharedProfile(ctx context.Context, profile string) (config.SharedConfig, error) {
	configPath, credentialsPath, err := sharedFilePaths()
	if err != nil {
		return config.SharedConfig{}, err
	}
	cfg, err := config.LoadSharedConfigProfile(ctx, profile, func(o *config.LoadSharedConfigOptions) {
		// The same files the SDK reads at sign-in, honouring AWS_CONFIG_FILE
		// and AWS_SHARED_CREDENTIALS_FILE.
		o.ConfigFiles = []string{configPath}
		o.CredentialsFiles = []string{credentialsPath}
	})
	var missing config.SharedConfigProfileNotExistError
	if errors.As(err, &missing) {
		return config.SharedConfig{}, fmt.Errorf("%w: %w", ErrProfileNotFound, err)
	}
	return cfg, err
}

// ProfileChoice contains only the fields shown before sign-in.
// An empty name selects the normal AWS credential chain.
type ProfileChoice struct {
	Name   string
	Region string
}

// StartupProfiles reads local settings without resolving credentials. If
// default is an exact alias, put the named profile in its place.
func StartupProfiles(ctx context.Context) ([]ProfileChoice, error) {
	names, err := ListProfiles()
	if err != nil {
		return nil, err
	}
	choices := make([]ProfileChoice, 0, len(names))
	var def *config.SharedConfig
	for _, name := range names {
		cfg, err := loadSharedProfile(ctx, name)
		if err != nil {
			// Leave the profile selectable so sign-in can report the error.
			choices = append(choices, ProfileChoice{Name: name})
			continue
		}
		choice := ProfileChoice{Name: name, Region: cfg.Region}
		// Compare all SDK settings, including role, account and endpoints.
		// No credentials or account IDs leave this function.
		cfg.Profile = ""
		if name == "default" {
			def = &cfg
		} else if def != nil && reflect.DeepEqual(*def, cfg) {
			choices[0] = choice
			def = nil
			continue
		}
		choices = append(choices, choice)
	}
	// An explicit profile, even "default", overrides environment credentials.
	// Without a default section, also keep instance and container roles reachable.
	env, _ := config.NewEnvConfig()
	if len(names) > 0 && (names[0] != "default" || env.Credentials.HasKeys() || env.WebIdentityTokenFilePath != "") {
		choices = append(choices, ProfileChoice{})
	}
	return choices, nil
}

// LoadProfileInfo reads a profile's kind and region without signing in.
func LoadProfileInfo(ctx context.Context, profile string) (ProfileInfo, error) {
	cfg, err := loadSharedProfile(ctx, profile)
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

// SSOLoginRequired identifies the profile that owns the missing or expired session.
type SSOLoginRequired struct {
	Profile string
	Err     error
}

func (e *SSOLoginRequired) Error() string { return "AWS SSO sign-in required: " + e.Err.Error() }
func (e *SSOLoginRequired) Unwrap() error { return e.Err }

func needsSSOLogin(err error) bool {
	if errors.Is(err, fs.ErrPermission) {
		return false
	}
	var legacy *ssocreds.InvalidTokenError
	var unauthorized *sso.UnauthorizedException
	var grant *ssooidc.InvalidGrantException
	var expired *ssooidc.ExpiredTokenException
	var client *ssooidc.InvalidClientException
	if errors.As(err, &legacy) || errors.As(err, &unauthorized) ||
		errors.As(err, &grant) || errors.As(err, &expired) || errors.As(err, &client) {
		return true
	}
	// The SDK uses untyped errors for local sso-session cache failures.
	// A network error during refresh does not mean the session expired.
	text := err.Error()
	return (errors.Is(err, fs.ErrNotExist) && strings.Contains(text, "failed to read cached SSO token file")) ||
		strings.Contains(text, "the SSO session has expired or is invalid") ||
		strings.Contains(text, "cached SSO token is expired") ||
		strings.Contains(text, "cached SSO token must contain") ||
		strings.Contains(text, "failed to parse cached SSO token file")
}

// ProfileFailureReason is a short plain reason why signing in to a profile
// failed, or "" when the failure is not one of the common ones.
func ProfileFailureReason(err error) string {
	if err == nil {
		return ""
	}
	if needsSSOLogin(err) {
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
	case strings.Contains(text, "mfa") || strings.Contains(text, "assumeroletokenprovider"):
		return "needs MFA"
	case strings.Contains(text, "no ec2 imds role found"), strings.Contains(text, "no valid credential"),
		strings.Contains(text, "failed to retrieve credentials"), strings.Contains(text, "static credentials are empty"):
		return "no credentials"
	}
	return ""
}
