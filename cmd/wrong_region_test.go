package cmd

import (
	"testing"

	"github.com/dcorbell/s3m/internal/awstest"
)

// wrongRegionErr is a body-less 301 from HeadObject, with the bucket's
// region header when region is set.
func wrongRegionErr(region string) error {
	var opts []awstest.Opt
	if region != "" {
		opts = append(opts, awstest.WithRegionHeader(region))
	}
	return awstest.Err("S3", "HeadObject", 301, "", "", opts...)
}

// The shared message has no CLI flags (the TUI uses it); the CLI adds them.
func TestWrongRegionKeepsCLIWording(t *testing.T) {
	if got, want := cliMessage(wrongRegionErr("eu-west-1")), "Bucket is in another region; reopen with --region eu-west-1."; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got, want := cliMessage(wrongRegionErr("")), "Bucket is in another region; reopen with the bucket's --region."; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
