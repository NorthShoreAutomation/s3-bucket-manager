package cmd

import (
	"bytes"
	"testing"
)

func TestNoProbeFlagReachesTheTUI(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want bool
	}{{nil, false}, {[]string{"--no-probe"}, true}} {
		prev := runTUI
		got := !tc.want
		runTUI = func(_, _, _ string, skip bool) error { got = skip; return nil }
		var out, errOut bytes.Buffer
		code := execute(rootCmd, tc.args, &out, &errOut)
		runTUI, noProbe = prev, false
		if code != 0 || got != tc.want {
			t.Fatalf("%v: exit %d, noProbe=%v, want %v\n%s", tc.args, code, got, tc.want, errOut.String())
		}
	}
}
