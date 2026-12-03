package aws

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/config"
)

// TestResolvedProfileMatchesTheSDK pins resolvedProfile to the profile the
// SDK actually loads: --profile, then AWS_PROFILE, then AWS_DEFAULT_PROFILE,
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
		got := resolvedProfile(tc.flag)
		if got != tc.want {
			t.Fatalf("%+v: resolvedProfile = %q, want %q", tc, got, tc.want)
		}
		var opts []func(*config.LoadOptions) error
		if tc.flag != "" {
			opts = append(opts, config.WithSharedConfigProfile(tc.flag))
		}
		cfg, err := config.LoadDefaultConfig(context.Background(), opts...)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Region != regions[got] {
			t.Fatalf("%+v: the SDK loaded region %q, which is not profile %q's", tc, cfg.Region, got)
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
