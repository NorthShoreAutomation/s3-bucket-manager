package aws

import (
	"context"
	"testing"
)

// TestResolvedProfileMatchesTheSDK pins the client's Profile to the profile
// the SDK actually loads: --profile, then AWS_PROFILE, then AWS_DEFAULT_PROFILE,
// then default. Each profile has its own region, so the loaded region shows
// which profile the SDK used.
func TestResolvedProfileMatchesTheSDK(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AWS_CONFIG_FILE", writeFile(t, dir, "config", `
[default]
region = us-east-1
[profile flag]
region = eu-west-1
[profile work]
region = eu-west-2
[profile legacy]
region = eu-west-3
`))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", writeFile(t, dir, "credentials", ""))
	t.Setenv("AWS_REGION", "")
	t.Setenv("AWS_DEFAULT_REGION", "")
	regions := map[string]string{"default": "us-east-1", "flag": "eu-west-1", "work": "eu-west-2", "legacy": "eu-west-3"}

	for _, tc := range []struct{ flag, profileEnv, defaultEnv, want string }{
		{"", "", "", "default"},
		{"", "", "legacy", "legacy"},
		{"", "work", "legacy", "work"},
		{"", "work", "", "work"},
		{"flag", "work", "legacy", "flag"},
	} {
		t.Setenv("AWS_PROFILE", tc.profileEnv)
		t.Setenv("AWS_DEFAULT_PROFILE", tc.defaultEnv)
		c, _, err := configuredClient(context.Background(), tc.flag, "")
		if err != nil {
			t.Fatal(err)
		}
		if c.Profile != tc.want || c.Region != regions[tc.want] {
			t.Fatalf("%+v: client says profile %q with region %q, want %q", tc, c.Profile, c.Region, tc.want)
		}
	}
}

// profileConfig writes a config with default, work and legacy profiles and
// clears every environment variable that picks a profile or region.
func profileConfig(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("AWS_CONFIG_FILE", writeFile(t, dir, "config", `
[default]
region = us-east-1
[profile work]
region = eu-west-2
[profile legacy]
region = eu-west-3
`))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", writeFile(t, dir, "credentials", ""))
	for _, k := range []string{"AWS_REGION", "AWS_DEFAULT_REGION", "AWS_PROFILE", "AWS_DEFAULT_PROFILE"} {
		t.Setenv(k, "")
	}
}

func TestClientRecordsTheProfileFromAWSProfile(t *testing.T) {
	profileConfig(t)
	t.Setenv("AWS_PROFILE", "work")
	c, _, err := configuredClient(context.Background(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if c.Profile != "work" || c.Region != "eu-west-2" {
		t.Fatalf("client profile %q, region %q; want work, eu-west-2", c.Profile, c.Region)
	}
	if c, _, _ := configuredClient(context.Background(), "legacy", ""); c.Profile != "legacy" {
		t.Fatalf("--profile must win over AWS_PROFILE: %q", c.Profile)
	}
}

// The SDK ignores an AWS_DEFAULT_PROFILE that names no section (only
// AWS_PROFILE and --profile must exist), and then loads no profile at all.
func TestMissingAWSDefaultProfileIsLabelledDefault(t *testing.T) {
	profileConfig(t)
	t.Setenv("AWS_DEFAULT_PROFILE", "gone")
	c, _, err := configuredClient(context.Background(), "", "")
	if err != nil {
		t.Fatalf("the SDK accepts a missing AWS_DEFAULT_PROFILE: %v", err)
	}
	if c.Profile != "default" {
		t.Fatalf("Profile = %q, want default", c.Profile)
	}

	t.Setenv("AWS_DEFAULT_PROFILE", "legacy")
	if c, _, _ := configuredClient(context.Background(), "", ""); c.Profile != "legacy" || c.Region != "eu-west-3" {
		t.Fatalf("an existing AWS_DEFAULT_PROFILE is used: %q, %q", c.Profile, c.Region)
	}

	t.Setenv("AWS_PROFILE", "gone")
	if _, _, err := configuredClient(context.Background(), "", ""); err == nil {
		t.Fatal("a missing AWS_PROFILE is an error, as in the SDK")
	}
}

// An S3 endpoint from a services section of the shared config never reaches
// cfg.BaseEndpoint; the S3 client resolves it itself. Probes must still be
// off for it.
func TestServicesSectionEndpointTurnsProbesOff(t *testing.T) {
	profileConfig(t)
	for _, k := range []string{"AWS_ENDPOINT_URL", "AWS_ENDPOINT_URL_S3", "AWS_IGNORE_CONFIGURED_ENDPOINT_URLS"} {
		t.Setenv(k, "")
	}
	dir := t.TempDir()
	t.Setenv("AWS_CONFIG_FILE", writeFile(t, dir, "config", `
[default]
region = us-east-1
[profile minio]
region = us-east-1
services = local-s3
[services local-s3]
s3 =
  endpoint_url = http://127.0.0.1:9000
`))
	c, _, err := configuredClient(context.Background(), "minio", "")
	if err != nil {
		t.Fatal(err)
	}
	if c.ProbesEnabled() {
		t.Fatal("probes must be off for an endpoint from a services section")
	}
	c, _, err = configuredClient(context.Background(), "default", "")
	if err != nil || !c.ProbesEnabled() {
		t.Fatalf("probes stay on for AWS itself: %v", err)
	}
}
