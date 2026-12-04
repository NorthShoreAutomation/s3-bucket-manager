package tui

import (
	"testing"

	"github.com/dcorbell/s3m/internal/awstest"
	"github.com/dcorbell/s3m/internal/model"
)

// The upload probe's If-Match needs read permission, so its 403 can come
// from a read denial as well as a write denial. Upload and New folder are
// reported denied only when reads in the folder were confirmed by a real
// request; otherwise they stay unknown and the action reports a real
// denial if one happens. Issue #113.

// readPolicyApp is a key whose s3m policy grants Read on bucket-a, so the
// Download probe is skipped and Download is known only from the policy.
func readPolicyApp(t *testing.T, s *accessS3) *accessApp {
	t.Helper()
	a := newAccessApp(t, s, nil)
	a.app.access.recordPolicy([]model.BucketAccess{{Bucket: "bucket-a", Permission: model.PermRead}})
	return a
}

// hintLabels lists the Files hints shown in the open folder.
func hintLabels(a *accessApp) map[string]bool {
	labels := map[string]bool{}
	for _, h := range a.app.buckets.filesHints() {
		labels[h.label] = true
	}
	return labels
}

func TestUploadProbeDenialWithReadsDeniedIsUnknown(t *testing.T) {
	// Another policy denies reads in the folder but allows writes: the
	// upload probe is refused for the read, and so is a read of the file.
	s := newAccessS3()
	s.putErr = awstest.Denied("S3", "PutObject", "s3:PutObject")
	s.headErr = awstest.Err("S3", "HeadObject", 403, "Forbidden", "Forbidden")
	a := readPolicyApp(t, s)
	a.openBucket("bucket-a")
	if _, p, _ := s.counts(); p != 1 {
		t.Fatalf("upload probes: %d", p)
	}
	for _, c := range []capability{capUpload, capNewFolder} {
		assertState(t, a.app.access, "bucket-a", "", c, stateUnknown, sourceNone)
		if v := a.app.access.view("bucket-a", "", c); v.note != noteReadsDenied {
			t.Fatalf("%v note = %q", c, v.note)
		}
	}
	// The hints agree with the n and u keys, which still work.
	if labels := hintLabels(a); !labels["upload"] || !labels["folder"] {
		t.Fatalf("hints hide Upload or New folder: %v", labels)
	}
}

func TestUploadProbeDenialWithReadsConfirmedIsDenied(t *testing.T) {
	// Reads work (the file reads back) and writes are denied: a denial.
	s := newAccessS3()
	s.putErr = awstest.Denied("S3", "PutObject", "s3:PutObject")
	a := readPolicyApp(t, s)
	a.openBucket("bucket-a")
	if h, p, _ := s.counts(); h != 1 || p != 1 {
		t.Fatalf("probes: %d head, %d put; want the upload probe and one read to confirm its denial", h, p)
	}
	for _, c := range []capability{capUpload, capNewFolder} {
		assertState(t, a.app.access, "bucket-a", "", c, stateDenied, sourceProbe)
	}
	if labels := hintLabels(a); labels["upload"] || labels["folder"] {
		t.Fatalf("hints offer denied Upload or New folder: %v", labels)
	}
}

func TestUploadProbeAllowedNeedsNoReadConfirmation(t *testing.T) {
	s := newAccessS3()
	a := readPolicyApp(t, s)
	a.openBucket("bucket-a")
	if h, p, _ := s.counts(); h != 0 || p != 1 {
		t.Fatalf("probes: %d head, %d put", h, p)
	}
	assertState(t, a.app.access, "bucket-a", "", capUpload, stateAllowed, sourceProbe)
}

func TestUploadProbeDenialKeptWhenDownloadProbeAllowed(t *testing.T) {
	// No s3m policy: the Download probe itself confirms reads, so no extra
	// read is sent and the denial stands.
	s := newAccessS3()
	s.putErr = awstest.Denied("S3", "PutObject", "s3:PutObject")
	a := newAccessApp(t, s, nil)
	a.openBucket("bucket-a")
	if h, p, _ := s.counts(); h != 1 || p != 1 {
		t.Fatalf("probes: %d head, %d put", h, p)
	}
	assertState(t, a.app.access, "bucket-a", "", capUpload, stateDenied, sourceProbe)
	assertState(t, a.app.access, "bucket-a", "", capNewFolder, stateDenied, sourceProbe)
}

func TestUploadProbeDenialAnsweredAfterADownloadDenialIsUnknown(t *testing.T) {
	// A download in the folder was denied while the probe was on its way.
	access := newSessionAccess()
	access.observeError("bucket-a", "sub/", awstest.Denied("S3", "GetObject", "s3:GetObject"))
	access.recordProbes(probeResultMsg{bucket: "bucket-a", prefix: "sub/",
		upload:  probeOutcome{ran: true, known: true},
		pending: []capability{capUpload, capNewFolder}})
	for _, c := range []capability{capUpload, capNewFolder} {
		assertState(t, access, "bucket-a", "sub/", c, stateUnknown, sourceNone)
		if v := access.view("bucket-a", "sub/", c); v.note != noteReadsDenied {
			t.Fatalf("%v note = %q", c, v.note)
		}
	}
}

func TestReadDenialObservedLaterDoubtsAProbedUploadDenial(t *testing.T) {
	access := newSessionAccess()
	access.recordProbes(probeResultMsg{bucket: "bucket-a", prefix: "sub/",
		upload:  probeOutcome{ran: true, known: true},
		pending: []capability{capUpload, capNewFolder}})
	assertState(t, access, "bucket-a", "sub/", capUpload, stateDenied, sourceProbe)
	access.observeError("bucket-a", "sub/", awstest.Denied("S3", "GetObject", "s3:GetObject"))
	for _, c := range []capability{capUpload, capNewFolder} {
		assertState(t, access, "bucket-a", "sub/", c, stateUnknown, sourceNone)
	}
	// An observed write denial is real and stays.
	access.observeError("bucket-a", "sub/", awstest.Denied("S3", "PutObject", "s3:PutObject"))
	access.observeError("bucket-a", "sub/", awstest.Denied("S3", "GetObject", "s3:GetObject"))
	assertState(t, access, "bucket-a", "sub/", capUpload, stateDenied, sourceObserved)
}
