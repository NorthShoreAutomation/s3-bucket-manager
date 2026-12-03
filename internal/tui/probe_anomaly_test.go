package tui

import (
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"

	"github.com/dcorbell/s3m/internal/awstest"
)

func TestDisabledProbesAreNotSent(t *testing.T) {
	s := newAccessS3()
	s.policyErr = awstest.Err("S3", "GetBucketPolicy", 404, "NoSuchBucketPolicy", "NoSuchBucketPolicy")
	a := newAccessApp(t, s, nil)
	a.app.client.DisableProbes()
	a.openBucket("bucket-a")
	if h, p, d := s.counts(); h+p+d != 0 {
		t.Fatalf("disabled probes sent: %d head, %d put, %d delete", h, p, d)
	}
	for _, c := range []capability{capDownload, capUpload, capDelete} {
		if state := a.app.access.lookup("bucket-a", "", c).state; state != stateUnknown {
			t.Fatalf("%v = %v, want unknown", c, state)
		}
	}
}

func TestProbeAnomalyStopsProbesForTheSession(t *testing.T) {
	s := newAccessS3()
	s.policyErr = awstest.Err("S3", "GetBucketPolicy", 404, "NoSuchBucketPolicy", "NoSuchBucketPolicy")
	s.putErr = nil // the server ignores If-Match and stores the probe object
	a := newAccessApp(t, s, nil)
	a.openBucket("bucket-a")
	if h, p, _ := s.counts(); h != 1 || p != 1 {
		t.Fatalf("probes: %d head, %d put", h, p)
	}
	// The only delete is the cleanup of the stored probe object; the delete
	// probe itself is not sent.
	if len(s.deletes) != 1 || s.deletes[0].IfMatch != nil || sdkaws.ToString(s.deletes[0].Key) != s.puts[0] {
		t.Fatalf("expected one unconditional cleanup of %q, got %+v", s.puts[0], s.deletes)
	}
	if state := a.app.access.lookup("bucket-a", "", capUpload).state; state != stateUnknown {
		t.Fatalf("upload = %v after an anomaly, want unknown", state)
	}
	if a.app.client.ProbesEnabled() {
		t.Fatal("probes must stay disabled for the session")
	}
	a.feed(a.step(key("r")))
	if h, p, d := s.counts(); h != 1 || p != 1 || d != 1 {
		t.Fatalf("probes resumed after an anomaly: %d head, %d put, %d delete", h, p, d)
	}
}
