package tui

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/awstest"
	"github.com/dcorbell/s3m/internal/model"
)

func fixedAccess() *sessionAccess {
	s := newSessionAccess()
	s.now = func() time.Time { return time.Date(2026, 12, 2, 14, 2, 0, 0, time.Local) }
	return s
}

func assertState(t *testing.T, s *sessionAccess, bucket, prefix string, c capability, want accessState, wantSource accessSource) {
	t.Helper()
	e := s.lookup(bucket, prefix, c)
	state, source := e.state, e.source
	if state != want || source != wantSource {
		t.Fatalf("%s at %q/%q = %v (%v), want %v (%v)", c.Label(), bucket, prefix, state, source, want, wantSource)
	}
}

func TestCapabilitiesHaveLabelsAndActions(t *testing.T) {
	for _, c := range append(append([]capability{}, bucketCapabilities...), accountCapabilities...) {
		if c.Label() == "" || len(c.Actions()) == 0 {
			t.Fatalf("capability %d lacks a label or actions", c)
		}
	}
	for action, want := range map[string][]capability{
		"s3:GetObject":        {capDownload, capShare},
		"s3:PutObject":        {capUpload, capNewFolder},
		"s3:DeleteObject":     {capDelete},
		"s3:ListBucket":       {capListFiles},
		"s3:PutBucketPolicy":  {capChangePublic},
		"iam:ListUsers":       {capManageUsers},
		"iam:CreateAccessKey": {capManageKeys},
		"s3:ListAllMyBuckets": {capListBuckets},
	} {
		got := capabilitiesFor(action)
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("capabilitiesFor(%s) = %v, want %v", action, got, want)
		}
	}
	if len(capabilitiesFor("kms:Decrypt")) != 0 {
		t.Fatal("KMS denials are per object and must not mark a bucket capability")
	}
}

func TestLookupFallsBackFromPrefixToBucketToUnknown(t *testing.T) {
	s := fixedAccess()
	assertState(t, s, "b", "docs/", capUpload, stateUnknown, sourceNone)
	s.record("b", "", capUpload, stateDenied, sourceProbe, "")
	assertState(t, s, "b", "docs/", capUpload, stateDenied, sourceProbe)
	s.record("b", "docs/", capUpload, stateAllowed, sourceProbe, "")
	assertState(t, s, "b", "docs/", capUpload, stateAllowed, sourceProbe)
	assertState(t, s, "b", "", capUpload, stateDenied, sourceProbe)
	assertState(t, s, "b", "other/", capUpload, stateDenied, sourceProbe)
	assertState(t, s, "other-bucket", "", capUpload, stateUnknown, sourceNone)
}

func TestAccountAndBucketWideCapabilitiesIgnorePrefix(t *testing.T) {
	s := fixedAccess()
	s.record("b", "docs/", capManageUsers, stateDenied, sourceDeduced, "iam:ListUsers")
	assertState(t, s, "", "", capManageUsers, stateDenied, sourceDeduced)
	assertState(t, s, "other", "x/", capManageUsers, stateDenied, sourceDeduced)
	s.record("b", "docs/", capChangePublic, stateDenied, sourceDeduced, "")
	assertState(t, s, "b", "", capChangePublic, stateDenied, sourceDeduced)
}

func TestPrecedencePolicyProbeDeducedObserved(t *testing.T) {
	s := fixedAccess()
	// Observed first, then each stronger source replaces it.
	s.record("b", "", capDelete, stateAllowed, sourceObserved, "")
	s.record("b", "", capDelete, stateDenied, sourceDeduced, "x")
	assertState(t, s, "b", "", capDelete, stateDenied, sourceDeduced)
	s.record("b", "", capDelete, stateAllowed, sourceProbe, "")
	assertState(t, s, "b", "", capDelete, stateAllowed, sourceProbe)
	s.record("b", "", capDelete, stateDenied, sourcePolicy, "Read + Write")
	assertState(t, s, "b", "", capDelete, stateDenied, sourcePolicy)
	// Weaker sources never override a stronger result...
	s.record("b", "", capDelete, stateAllowed, sourceProbe, "")
	assertState(t, s, "b", "", capDelete, stateDenied, sourcePolicy)
	// ...except an observed success, which replaces any denial: the action
	// just worked.
	s.record("b", "", capDelete, stateAllowed, sourceObserved, "")
	assertState(t, s, "b", "", capDelete, stateAllowed, sourceObserved)
	// The same source refreshes its own result.
	s.record("b", "", capUpload, stateDenied, sourceProbe, "")
	s.record("b", "", capUpload, stateAllowed, sourceProbe, "")
	assertState(t, s, "b", "", capUpload, stateAllowed, sourceProbe)
	// A stronger source at bucket level beats a weaker one at the prefix.
	s.record("b", "", capShare, stateAllowed, sourcePolicy, "Read")
	s.record("b", "docs/", capShare, stateDenied, sourceDeduced, "")
	assertState(t, s, "b", "docs/", capShare, stateAllowed, sourcePolicy)
}

func TestObservedSuccessOverridesAProbeDenial(t *testing.T) {
	s := fixedAccess()
	s.record("b", "docs/", capDelete, stateDenied, sourceProbe, "")
	s.observeSuccess("b", "docs/", capDelete)
	assertState(t, s, "b", "docs/", capDelete, stateAllowed, sourceObserved)
}

func TestObservedDenialOverridesPolicyAllowed(t *testing.T) {
	s := fixedAccess()
	s.recordPolicy([]model.BucketAccess{{Bucket: "b", Permission: model.PermReadWriteDelete}})
	assertState(t, s, "b", "", capDelete, stateAllowed, sourcePolicy)
	s.observeError("b", "docs/", awstest.Denied("S3", "DeleteObject", "s3:DeleteObject"))
	assertState(t, s, "b", "docs/", capDelete, stateDenied, sourceObserved)
	assertState(t, s, "b", "", capDelete, stateAllowed, sourcePolicy)
	// At bucket level too, and in either arrival order.
	s.observeError("b", "", awstest.Denied("S3", "PutObject", "s3:PutObject"))
	assertState(t, s, "b", "", capUpload, stateDenied, sourceObserved)
	late := fixedAccess()
	late.observeError("b", "", awstest.Denied("S3", "PutObject", "s3:PutObject"))
	late.recordPolicy([]model.BucketAccess{{Bucket: "b", Permission: model.PermReadWrite}})
	assertState(t, late, "b", "", capUpload, stateDenied, sourceObserved)
	// The s3m policy makes no claim about what it does not grant; an
	// observed success settles it.
	assertState(t, late, "b", "", capDelete, stateUnknown, sourceNone)
	late.observeSuccess("b", "", capDelete)
	assertState(t, late, "b", "", capDelete, stateAllowed, sourceObserved)
}

func TestPolicyLevelsMapToCapabilities(t *testing.T) {
	s := fixedAccess()
	s.recordPolicy([]model.BucketAccess{
		{Bucket: "r", Permission: model.PermRead},
		{Bucket: "rw", Permission: model.PermReadWrite},
		{Bucket: "rwd", Permission: model.PermReadWriteDelete},
	})
	want := map[string]map[capability]accessState{
		"r":   {capListFiles: stateAllowed, capDownload: stateAllowed, capShare: stateAllowed},
		"rw":  {capListFiles: stateAllowed, capDownload: stateAllowed, capShare: stateAllowed, capUpload: stateAllowed, capNewFolder: stateAllowed},
		"rwd": {capListFiles: stateAllowed, capDownload: stateAllowed, capShare: stateAllowed, capUpload: stateAllowed, capNewFolder: stateAllowed, capDelete: stateAllowed},
	}
	for bucket, caps := range want {
		for c, st := range caps {
			assertState(t, s, bucket, "x/", c, st, sourcePolicy)
		}
		// The s3m policy says nothing about public settings, and it never
		// denies what it does not grant: another policy may grant it.
		assertState(t, s, bucket, "", capChangePublic, stateUnknown, sourceNone)
		for _, c := range probeCapabilities {
			if _, granted := caps[c]; !granted {
				assertState(t, s, bucket, "x/", c, stateUnknown, sourceNone)
			}
		}
	}
	reason := s.lookup("rw", "", capUpload).reason
	if reason != "Read + Write" {
		t.Fatalf("reason = %q", reason)
	}
	if got := s.lookup("rw", "", capUpload).describe(); got != "policy: Read + Write" {
		t.Fatalf("describe = %q", got)
	}
}

func TestDeductions(t *testing.T) {
	s := fixedAccess()
	s.observeError("b", "", fmt.Errorf("%w: %w", awsClient.ErrPolicyUnreadable, awstest.Denied("S3", "GetBucketPolicy", "s3:GetBucketPolicy")))
	assertState(t, s, "b", "", capChangePublic, stateDenied, sourceDeduced)
	assertState(t, s, "b", "", capReadPublic, stateDenied, sourceObserved)
	if got := s.lookup("b", "", capChangePublic).describe(); got != "bucket policy not readable" {
		t.Fatalf("describe = %q", got)
	}

	s.observeError("", "", awstest.Denied("IAM", "ListUsers", "iam:ListUsers"))
	assertState(t, s, "", "", capManageUsers, stateDenied, sourceDeduced)
	if got := s.lookup("", "", capManageUsers).describe(); got != "iam:ListUsers" {
		t.Fatalf("describe = %q", got)
	}
	s.observeError("", "", awstest.Denied("S3", "ListBuckets", "s3:ListAllMyBuckets"))
	assertState(t, s, "", "", capListBuckets, stateDenied, sourceDeduced)

	// Only denials are recorded; other failures make no claim.
	other := fixedAccess()
	other.observeError("b", "", errors.New("network down"))
	other.observeError("b", "", awstest.APIErr("S3", "PutObject", "ExpiredToken", ""))
	if len(other.entries) != 0 {
		t.Fatalf("non-denials recorded: %v", other.entries)
	}
}

func TestDescribeShowsSourceAndTime(t *testing.T) {
	s := fixedAccess()
	s.record("b", "", capDelete, stateDenied, sourceProbe, "")
	if got := s.lookup("b", "", capDelete).describe(); got != "probe, 14:02" {
		t.Fatalf("describe = %q", got)
	}
	s.observeError("b", "", awstest.Denied("S3", "PutObject", "s3:PutObject"))
	if got := s.lookup("b", "", capUpload).describe(); got != "s3:PutObject, 14:02" {
		t.Fatalf("describe = %q", got)
	}
	s.observeSuccess("b", "", capDownload)
	if got := s.lookup("b", "", capDownload).describe(); got != "worked at 14:02" {
		t.Fatalf("describe = %q", got)
	}
	if got := s.lookup("b", "", capShare).describe(); got != "" {
		t.Fatalf("unknown describe = %q", got)
	}
	for st, want := range map[accessState]string{stateUnknown: "unknown", stateAllowed: "allowed", stateDenied: "not permitted"} {
		if st.String() != want {
			t.Fatalf("%d = %q", st, st.String())
		}
	}
}

func TestSummary(t *testing.T) {
	s := fixedAccess()
	check := func(bucket, prefix, want string, tone summaryTone) {
		t.Helper()
		got := s.summary(bucket, prefix)
		if got.label != want || got.tone != tone {
			t.Fatalf("Summary(%q, %q) = %q tone %d, want %q tone %d", bucket, prefix, got.label, got.tone, want, tone)
		}
	}
	check("b", "", "", toneDim)
	s.recordPolicy([]model.BucketAccess{{Bucket: "managed", Permission: model.PermReadWrite}, {Bucket: "ro", Permission: model.PermRead}})
	check("managed", "docs/", "Read + Write", toneGood)
	check("ro", "", "Read", toneReadOnly)
	// A deduced public-access denial does not contradict the s3m policy.
	s.record("managed", "", capChangePublic, stateDenied, sourceDeduced, "bucket policy not readable")
	check("managed", "", "Read + Write", toneGood)
	// A granted capability that fails is named.
	s.observeError("managed", "", awstest.Denied("S3", "PutObject", "s3:PutObject"))
	check("managed", "", "Read + Write (no upload)", toneWarn)

	// Without a policy, the checks decide.
	for _, c := range probeCapabilities {
		s.record("open", "", c, stateAllowed, sourceProbe, "")
	}
	check("open", "", "Read + Write", toneGood)
	s.record("open", "", capDelete, stateDenied, sourceProbe, "")
	check("open", "", "Read + Write (no delete)", toneGood)
	s.record("read", "", capDownload, stateAllowed, sourceProbe, "")
	s.record("read", "", capUpload, stateDenied, sourceProbe, "")
	check("read", "", "Read (no upload)", toneReadOnly)
	s.record("none", "", capListFiles, stateDenied, sourceProbe, "")
	check("none", "", "not permitted", toneWarn)
	s.setChecking("pending", "", true, capListFiles)
	check("pending", "", "checking…", toneDim)
	check("", "", "", toneDim)
}

func TestProbeBookkeeping(t *testing.T) {
	s := fixedAccess()
	if s.isClaimed("b", "docs/", capDownload) || !s.claim("b", "docs/", capDownload) {
		t.Fatal("new folder needs probing")
	}
	if s.claim("b", "docs/", capDownload) || !s.isClaimed("b", "docs/", capDownload) {
		t.Fatal("folder probed twice")
	}
	if s.isClaimed("b", "", capDownload) {
		t.Fatal("probes are per folder")
	}
	s.forgetProbe("b", "docs/")
	if s.isClaimed("b", "docs/", capDownload) {
		t.Fatal("r must re-run probes")
	}
	var nilAccess *sessionAccess
	if nilAccess.claim("b", "", capDownload) || nilAccess.summary("b", "").String() != "" {
		t.Fatal("nil record must be inert")
	}
	nilAccess.record("b", "", capDelete, stateDenied, sourceProbe, "")
	if st := nilAccess.lookup("b", "", capDelete).state; st != stateUnknown {
		t.Fatal("nil record must be inert")
	}
	if !strings.Contains(levelLabel(model.PermReadWriteDelete), "Delete") {
		t.Fatal("level label")
	}
}

// The s3m inline policy is not the key's only possible grant: a group or
// managed policy may add PutObject to a Read key. An upload that works must
// show as allowed everywhere, not as "not permitted (policy: Read)".
// Review: #97 comment 4785342417.
func TestExtraGrantBeyondTheS3mPolicyIsAllowed(t *testing.T) {
	s := fixedAccess()
	s.recordPolicy([]model.BucketAccess{{Bucket: "b", Permission: model.PermRead}})
	assertState(t, s, "b", "", capUpload, stateUnknown, sourceNone)
	s.observeSuccess("b", "", capUpload)
	s.observeSuccess("b", "x/", capUpload)
	assertState(t, s, "b", "", capUpload, stateAllowed, sourceObserved)
	assertState(t, s, "b", "x/", capUpload, stateAllowed, sourceObserved)

	// The top bar does not call the bucket read-only once an upload worked.
	if got := s.summary("b", "x/"); got.label != "Read + Write" || got.tone != toneGood {
		t.Fatalf("summary = %q tone %d, want Read + Write", got.label, got.tone)
	}
	// The border hint and the Commands panel offer the upload.
	hints := fmt.Sprint(screenHints(screenIDFiles, s, "b", "x/", "u"))
	if !strings.Contains(hints, "upload") {
		t.Fatalf("upload hint hidden: %s", hints)
	}
	c := newCommandsPanel(screenIDFiles, anyRow, s, "b", "x/")
	for i, a := range c.items {
		if a.need == capUpload && c.statusAt(i).state != stateAllowed {
			t.Fatalf("Commands lists %q as %v", a.label, c.statusAt(i).state)
		}
	}
}

// A prefix-scoped extra grant: the bucket-root Upload probe is denied, then
// an upload into x/ works. The folder's observed success is shown there,
// not hidden by the bucket-level denial. Review: #97 comment 4785342417
// (follow-up).
func TestObservedSuccessInAFolderBeatsABucketDenial(t *testing.T) {
	s := fixedAccess()
	s.recordPolicy([]model.BucketAccess{{Bucket: "b", Permission: model.PermRead}})
	s.record("b", "", capUpload, stateDenied, sourceProbe, "")
	s.observeSuccess("b", "x/", capUpload)
	assertState(t, s, "b", "x/", capUpload, stateAllowed, sourceObserved)
	assertState(t, s, "b", "", capUpload, stateDenied, sourceProbe)
	assertState(t, s, "b", "y/", capUpload, stateDenied, sourceProbe)
	if got := s.summary("b", "x/").label; got != "Read + Write" {
		t.Fatalf("summary in x/ = %q", got)
	}
	if hints := fmt.Sprint(screenHints(screenIDFiles, s, "b", "x/", "u")); !strings.Contains(hints, "upload") {
		t.Fatalf("upload hint hidden in x/: %s", hints)
	}
	c := newCommandsPanel(screenIDFiles, anyRow, s, "b", "x/")
	for i, a := range c.items {
		if a.need == capUpload && c.statusAt(i).state != stateAllowed {
			t.Fatalf("Commands lists %q as %v in x/", a.label, c.statusAt(i).state)
		}
	}
}
