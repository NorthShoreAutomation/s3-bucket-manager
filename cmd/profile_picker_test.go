package cmd

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
)

func TestDashboardProfilePicker(t *testing.T) {
	ssoConfig(t)
	prev := runTUI
	t.Cleanup(func() { runTUI = prev; resetCLIGlobals() })

	for _, tc := range []struct {
		name, flag, env, fallback, input, want string
		piped, json, cancel, relaunch, keys    bool
	}{
		{name: "choose and confirm last choice on next launch", input: "\x1b[B\r", want: "legacy", relaunch: true},
		{name: "use shell credentials alongside default", input: "\x1b[A\r", keys: true, relaunch: true},
		{name: "escape before connecting", input: "\x1b", cancel: true},
		{name: "explicit", flag: "work", want: "work"},
		{name: "environment", env: "work"},
		{name: "legacy environment", fallback: "prod"},
		{name: "piped", piped: true},
		{name: "json", json: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("AWS_PROFILE", tc.env)
			t.Setenv("AWS_DEFAULT_PROFILE", tc.fallback)
			if tc.keys {
				t.Setenv("AWS_ACCESS_KEY_ID", "test")
				t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
			}
			profile, region, bucket, noProbe, jsonOut = tc.flag, "eu-west-1", "demo", true, tc.json
			calls := 0
			runTUI = func(p, r, b string, skip bool) error {
				calls++
				if p != tc.want || r != "eu-west-1" || b != "demo" || !skip {
					t.Fatalf("unexpected dashboard launch %q %q %q %t", p, r, b, skip)
				}
				return nil
			}
			cmd := &cobra.Command{}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			cmd.SetContext(ctx)
			in := strings.NewReader(tc.input)
			cmd.SetIn(in)
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			if err := startDashboard(cmd, !tc.piped); err != nil {
				t.Fatal(err)
			}
			if tc.cancel && calls != 0 || !tc.cancel && calls != 1 {
				t.Fatalf("dashboard started %d times", calls)
			}
			if tc.input == "" && out.Len() != 0 || in.Len() != 0 || profile != tc.flag {
				t.Fatalf("unexpected input or output, or changed --profile: %q, %d, %q", out.String(), in.Len(), profile)
			}
			if tc.relaunch {
				enter := strings.NewReader("\r")
				cmd.SetIn(enter)
				if err := startDashboard(cmd, true); err != nil || calls != 2 || enter.Len() != 0 {
					t.Fatalf("second launch did not confirm the saved selection: %d calls, %v", calls, err)
				}
			}
		})
	}
}
