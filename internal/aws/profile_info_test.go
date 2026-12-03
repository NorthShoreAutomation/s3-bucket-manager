package aws

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/credentials/ssocreds"
	"github.com/aws/smithy-go"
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
`))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", writeFile(t, dir, "credentials", `
[default]
aws_access_key_id = AKIAEXAMPLEEXAMPLE00
aws_secret_access_key = `+secretValue+`
`))
	for name, want := range map[string]ProfileInfo{
		"default": {Kind: ProfileIAMUser, Region: "us-east-1"},
		"role":    {Kind: ProfileRole, Region: "eu-west-1"},
		"mfa":     {Kind: ProfileRole, NeedsMFA: true},
		"sso":     {Kind: ProfileSSO, Region: "us-west-2"},
		"process": {Kind: ProfileProcess, Region: "ap-southeast-2", CredentialProcess: true},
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
		return &smithy.OperationError{ServiceID: "STS", OperationName: "GetCallerIdentity", Err: &smithy.GenericAPIError{Code: code, Message: "arn:aws:iam::111122223333:user/x"}}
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
