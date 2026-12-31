package aws

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/credentials/ssocreds"
	sso "github.com/aws/aws-sdk-go-v2/service/sso/types"
	ssooidc "github.com/aws/aws-sdk-go-v2/service/ssooidc/types"

	"github.com/dcorbell/s3m/internal/awstest"
)

func TestLoadProfileInfoReadsTypeAndRegionOnly(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AWS_CONFIG_FILE", writeFile(t, dir, "config", `
[default]
region = us-east-1
[profile role]
region = eu-west-1
role_arn = arn:aws:iam::111122223333:role/Admin
source_profile = default
[profile mfa]
role_arn = arn:aws:iam::111122223333:role/Admin
source_profile = default
mfa_serial = arn:aws:iam::111122223333:mfa/me
[profile sso]
sso_session = corp
sso_account_id = 111122223333
sso_role_name = Dev
region = us-west-2
[sso-session corp]
sso_start_url = https://example.awsapps.com/start
sso_region = us-east-1
[profile process]
credential_process = /bin/false
region = ap-southeast-2
[profile chained]
role_arn = arn:aws:iam::111122223333:role/Admin
source_profile = process
[profile chained-twice]
role_arn = arn:aws:iam::111122223333:role/Reader
source_profile = chained
[profile mfa-middle]
role_arn = arn:aws:iam::111122223333:role/Reader
source_profile = mfa
[profile keys-with-mfa-line]
mfa_serial = arn:aws:iam::111122223333:mfa/me
[profile role-on-keys]
role_arn = arn:aws:iam::111122223333:role/Reader
source_profile = keys-with-mfa-line
`))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", writeFile(t, dir, "credentials", `
[default]
aws_access_key_id = AKIAEXAMPLEEXAMPLE00
aws_secret_access_key = `+secretValue+`
[keys-with-mfa-line]
aws_access_key_id = AKIAEXAMPLEEXAMPLE01
aws_secret_access_key = `+secretValue+`
`))
	for name, want := range map[string]ProfileInfo{
		"default": {Kind: ProfileIAMUser, Region: "us-east-1"},
		"role":    {Kind: ProfileRole, Region: "eu-west-1"},
		"mfa":     {Kind: ProfileRole, NeedsMFA: true},
		"sso":     {Kind: ProfileSSO, Region: "us-west-2"},
		"process": {Kind: ProfileProcess, Region: "ap-southeast-2", CredentialProcess: true},
		// A role whose source_profile chain ends in credential_process runs
		// that command too, and an mfa_serial anywhere on the chain prompts.
		"chained":       {Kind: ProfileRole, CredentialProcess: true},
		"chained-twice": {Kind: ProfileRole, CredentialProcess: true},
		"mfa-middle":    {Kind: ProfileRole, NeedsMFA: true},
		// mfa_serial on a source that assumes no role is not used.
		"role-on-keys": {Kind: ProfileRole},
	} {
		got, err := LoadProfileInfo(context.Background(), name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s = %+v, want %+v", name, got, want)
		}
		if strings.Contains(fmt.Sprintf("%+v", got), secretValue) || strings.Contains(fmt.Sprintf("%+v", got), "AKIA") {
			t.Fatalf("%s info kept a key value", name)
		}
	}
	if _, err := LoadProfileInfo(context.Background(), "missing"); err == nil {
		t.Fatal("a missing profile must be an error")
	}
}

func TestProfileFailureReasonIsPlain(t *testing.T) {
	api := func(code string) error {
		return awstest.APIErr("STS", "GetCallerIdentity", code, "arn:aws:iam::111122223333:user/x")
	}
	for want, err := range map[string]error{
		"SSO session expired": &ssocreds.InvalidTokenError{Err: errors.New("the SSO session has expired or is invalid")},
		"invalid key":         api("InvalidClientTokenId"),
		"session expired":     api("ExpiredToken"),
		"needs MFA":           errors.New("assume role with MFA enabled, but AssumeRoleTokenProvider session option not set."),
		"no credentials":      errors.New("failed to refresh cached credentials, no EC2 IMDS role found"),
		"timed out":           context.DeadlineExceeded,
		"":                    errors.New("something else"),
	} {
		if got := ProfileFailureReason(err); got != want {
			t.Fatalf("reason(%v) = %q, want %q", err, got, want)
		}
	}
	if got := ProfileFailureReason(fmt.Errorf("unable to get AWS account info: %w", api("SignatureDoesNotMatch"))); got != "invalid key" {
		t.Fatalf("wrapped signature error = %q", got)
	}
}

// A profile missing from the shared files is ErrProfileNotFound; an
// unreadable file is not. The profile dialog checks the first and holds
// back the second. Issue #112 comment.
func TestLoadProfileInfoTellsMissingFromUnreadable(t *testing.T) {
	dir := t.TempDir()
	config := writeFile(t, dir, "config", "[profile work]\nregion = us-east-1\n")
	t.Setenv("AWS_CONFIG_FILE", config)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", writeFile(t, dir, "credentials", ""))
	if _, err := LoadProfileInfo(context.Background(), "absent"); !errors.Is(err, ErrProfileNotFound) {
		t.Fatalf("missing profile: %v", err)
	}
	t.Setenv("AWS_CONFIG_FILE", dir) // a directory: it can't be read as a file
	_, err := LoadProfileInfo(context.Background(), "work")
	if err == nil || errors.Is(err, ErrProfileNotFound) {
		t.Fatalf("unreadable config: %v", err)
	}
}

func TestSSOFailureReasonDistinguishesSignInFromOtherErrors(t *testing.T) {
	for _, tc := range []struct {
		err    error
		signIn bool
	}{
		{&sso.UnauthorizedException{}, true},
		{&ssooidc.InvalidGrantException{}, true},
		{&ssooidc.ExpiredTokenException{}, true},
		{&ssooidc.InvalidClientException{}, true},
		{&ssooidc.AccessDeniedException{}, false},
		{awstest.APIErr("STS", "AssumeRole", "AccessDenied", "role refused"), false},
		{errors.New("unable to refresh SSO token, connection refused"), false},
		{fmt.Errorf("failed to read cached SSO token file, %w", fs.ErrPermission), false},
		{&ssocreds.InvalidTokenError{Err: fs.ErrPermission}, false},
	} {
		err := fmt.Errorf("get credentials: %w", tc.err)
		if got := ProfileFailureReason(err); (got == "SSO session expired") != tc.signIn {
			t.Errorf("%v: reason %q, needs login %t", err, got, tc.signIn)
		}
	}
}

func clearProfileEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{"AWS_ACCESS_KEY_ID", "AWS_ACCESS_KEY", "AWS_SECRET_ACCESS_KEY", "AWS_SECRET_KEY", "AWS_WEB_IDENTITY_TOKEN_FILE"} {
		t.Setenv(key, "")
	}
}

func TestStartupProfilesPromotesExactDefaultAlias(t *testing.T) {
	clearProfileEnv(t)
	dir := t.TempDir()
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", writeFile(t, dir, "credentials", ""))
	const source = `
sso_session = office
sso_account_id = 111122223333
sso_role_name = Reader
region = us-west-2
`
	t.Setenv("AWS_CONFIG_FILE", writeFile(t, dir, "config", `
[sso-session office]
sso_start_url = https://example.awsapps.com/start
sso_region = us-west-2
[default]`+source+`
[profile archive]`+strings.Replace(source, "111122223333", "444455556666", 1)+`
[profile dev]`+strings.Replace(source, "Reader", "Developer", 1)+`
[profile east]`+strings.Replace(source, "us-west-2", "us-east-1", 1)+`
[profile local]`+source+`
endpoint_url = https://example.invalid
[profile work]`+source+`
[profile prod]
role_arn = arn:aws:iam::111122223333:role/Production
source_profile = work
region = eu-west-2
`))
	got, err := StartupProfiles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []ProfileChoice{
		{"work", "us-west-2"}, {"archive", "us-west-2"}, {"dev", "us-west-2"},
		{"east", "us-east-1"}, {"local", "us-west-2"}, {"prod", "eu-west-2"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("startup choices %+v, want %+v", got, want)
	}
	names, err := ListProfiles()
	if err != nil || len(names) != len(want)+1 || names[0] != "default" {
		t.Fatalf("existing switcher lost default: %v, %v", names, err)
	}
	t.Setenv("AWS_WEB_IDENTITY_TOKEN_FILE", "unused")
	got, err = StartupProfiles(t.Context())
	if err != nil || !reflect.DeepEqual(got, append(want, ProfileChoice{})) {
		t.Fatalf("missing automatic option for web identity: %v, %v", got, err)
	}
}

func TestStartupProfilesPreservesDistinctDefaultAndNeverStartsHelpers(t *testing.T) {
	clearProfileEnv(t)
	marker := awstest.CredentialProcessConfig(t, `
[default]
region = us-west-2
credential_process = /bin/false
[profile other]
region = us-west-2
credential_process = /bin/true
`)
	choices, err := StartupProfiles(t.Context())
	if err != nil || len(choices) != 4 || choices[0].Name != "default" {
		t.Fatalf("choices %v, err %v", choices, err)
	}
	if _, err := os.Stat(marker); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a helper ran or its marker was unreadable: %v", err)
	}
}
