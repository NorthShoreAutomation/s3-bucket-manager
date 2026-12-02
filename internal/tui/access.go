package tui

import (
	"errors"
	"time"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/model"
)

// capability is a user-facing action whose permission s3m tracks for the
// session. Bucket capabilities are kept per bucket and folder; account
// capabilities are kept once.
type capability int

// capNone marks an action that needs no tracked capability.
const capNone capability = -1

const (
	capListFiles capability = iota
	capDownload
	capShare
	capUpload
	capNewFolder
	capDelete
	capReadPublic
	capChangePublic
	capListBuckets
	capCreateBucket
	capDeleteBucket
	capManageUsers
	capManageKeys
)

type capabilityInfo struct {
	label   string
	actions []string
	account bool // account-level: bucket and prefix are ignored
	bucket  bool // bucket-wide: prefix is ignored
}

var capabilityTable = map[capability]capabilityInfo{
	capListFiles:    {label: "List files", actions: []string{"s3:ListBucket"}},
	capDownload:     {label: "Download", actions: []string{"s3:GetObject"}},
	capShare:        {label: "Share link", actions: []string{"s3:GetObject"}},
	capUpload:       {label: "Upload", actions: []string{"s3:PutObject"}},
	capNewFolder:    {label: "New folder", actions: []string{"s3:PutObject"}},
	capDelete:       {label: "Delete", actions: []string{"s3:DeleteObject"}},
	capReadPublic:   {label: "Read public settings", actions: []string{"s3:GetBucketPolicy", "s3:GetBucketPublicAccessBlock"}, bucket: true},
	capChangePublic: {label: "Change public access", actions: []string{"s3:PutBucketPolicy", "s3:DeleteBucketPolicy", "s3:PutBucketPublicAccessBlock"}, bucket: true},
	capListBuckets:  {label: "List buckets", actions: []string{"s3:ListAllMyBuckets"}, account: true},
	capCreateBucket: {label: "Create bucket", actions: []string{"s3:CreateBucket", "s3:PutBucketPublicAccessBlock"}, account: true},
	capDeleteBucket: {label: "Delete bucket", actions: []string{"s3:DeleteBucket", "s3:ListBucketVersions", "s3:DeleteObjectVersion"}, account: true},
	capManageUsers: {label: "Manage users", account: true, actions: []string{
		"iam:ListUsers", "iam:ListUserTags", "iam:CreateUser", "iam:TagUser", "iam:DeleteUser",
		"iam:GetUserPolicy", "iam:PutUserPolicy", "iam:DeleteUserPolicy", "iam:ListUserPolicies"}},
	capManageKeys: {label: "Manage keys", account: true, actions: []string{
		"iam:ListAccessKeys", "iam:CreateAccessKey", "iam:UpdateAccessKey", "iam:DeleteAccessKey"}},
}

// bucketCapabilities and accountCapabilities list every capability in
// display order.
var (
	bucketCapabilities  = []capability{capListFiles, capDownload, capShare, capUpload, capNewFolder, capDelete, capReadPublic, capChangePublic}
	accountCapabilities = []capability{capListBuckets, capCreateBucket, capDeleteBucket, capManageUsers, capManageKeys}
	// probeCapabilities are the ones a folder's listing and probes can settle.
	probeCapabilities = []capability{capListFiles, capDownload, capShare, capUpload, capNewFolder, capDelete}
)

// Label is the user-facing name.
func (c capability) Label() string { return capabilityTable[c].label }

// Actions are the IAM actions the capability needs.
func (c capability) Actions() []string { return capabilityTable[c].actions }

// capabilitiesFor returns the capabilities that need action, in display order.
// The create-bucket public access block call is not mapped back: a denial of
// it means public settings, not bucket creation, failed.
func capabilitiesFor(action string) []capability {
	var caps []capability
	for _, c := range append(append([]capability{}, bucketCapabilities...), accountCapabilities...) {
		if c == capCreateBucket && action == "s3:PutBucketPublicAccessBlock" {
			continue
		}
		for _, a := range c.Actions() {
			if a == action {
				caps = append(caps, c)
				break
			}
		}
	}
	return caps
}

type accessState int

const (
	stateUnknown accessState = iota
	stateAllowed
	stateDenied
)

func (s accessState) String() string {
	switch s {
	case stateAllowed:
		return "allowed"
	case stateDenied:
		return "not permitted"
	}
	return "not checked yet"
}

// accessSource says where a result came from. Lower values take precedence.
type accessSource int

const (
	sourceNone accessSource = iota
	sourcePolicy
	sourceProbe
	sourceDeduced
	sourceObserved
)

type accessKey struct {
	bucket, prefix string
	cap            capability
}

type accessEntry struct {
	state  accessState
	source accessSource
	reason string
	at     time.Time
}

// describe says where the result came from, for the Details tab.
func (e accessEntry) describe() string {
	clock := e.at.Local().Format("15:04")
	switch e.source {
	case sourcePolicy:
		return "policy: " + e.reason
	case sourceProbe:
		return "probe, " + clock
	case sourceDeduced:
		return e.reason
	case sourceObserved:
		if e.reason != "" {
			return e.reason + ", " + clock
		}
		return "worked at " + clock
	}
	return ""
}

// beats reports whether a takes precedence over b: policy, then probe, then
// deduced, then observed. The exception is an observed denial, which beats a
// policy "allowed": a bucket policy, SCP or permissions boundary can still
// deny what the s3m policy grants.
func (a accessEntry) beats(b accessEntry) bool {
	if b.state == stateUnknown {
		return a.state != stateUnknown
	}
	if a.state == stateUnknown {
		return false
	}
	if a.source == sourceObserved && a.state == stateDenied && b.source == sourcePolicy && b.state == stateAllowed {
		return true
	}
	if b.source == sourceObserved && b.state == stateDenied && a.source == sourcePolicy && a.state == stateAllowed {
		return false
	}
	return a.source < b.source
}

type folderKey struct{ bucket, prefix string }

// sessionAccess records what the current credentials may do, learned from
// the caller's own s3m policy, probes, deductions and observed results. One
// instance is shared by pointer between App and its sub-models and is only
// written from Update, like the request counters.
type sessionAccess struct {
	entries      map[accessKey]accessEntry
	policyLevels map[string]model.PermissionLevel
	probed       map[folderKey]bool
	now          func() time.Time
}

func newSessionAccess() *sessionAccess {
	return &sessionAccess{
		entries:      map[accessKey]accessEntry{},
		policyLevels: map[string]model.PermissionLevel{},
		probed:       map[folderKey]bool{},
		now:          time.Now,
	}
}

// normalize drops the parts of a key that a capability ignores.
func normalize(bucket, prefix string, c capability) accessKey {
	info := capabilityTable[c]
	switch {
	case info.account:
		return accessKey{cap: c}
	case info.bucket:
		return accessKey{bucket: bucket, cap: c}
	}
	return accessKey{bucket: bucket, prefix: prefix, cap: c}
}

// Record stores a result unless a result from a stronger source is already
// stored for the same key. A result from the same source replaces the old one.
func (s *sessionAccess) Record(bucket, prefix string, c capability, state accessState, source accessSource, reason string) {
	if s == nil || state == stateUnknown {
		return
	}
	key := normalize(bucket, prefix, c)
	next := accessEntry{state: state, source: source, reason: reason, at: s.now()}
	if old, ok := s.entries[key]; ok && old.source != source && old.beats(next) {
		// An observed success always replaces a denial, whatever its
		// source: the action just worked here.
		if !(source == sourceObserved && state == stateAllowed && old.state == stateDenied) {
			return
		}
	}
	s.entries[key] = next
}

// Lookup returns the result for c in bucket/prefix, falling back from the
// exact prefix to the bucket, then to unknown. A bucket-level result from a
// stronger source wins over a weaker folder result.
func (s *sessionAccess) Lookup(bucket, prefix string, c capability) accessEntry {
	if s == nil {
		return accessEntry{}
	}
	key := normalize(bucket, prefix, c)
	exact := s.entries[key]
	if key.prefix == "" {
		return exact
	}
	key.prefix = ""
	wide := s.entries[key]
	if wide.beats(exact) && (exact.state == stateUnknown || wide.source != exact.source) {
		return wide
	}
	return exact
}

// Exact returns the result recorded for c at exactly bucket/prefix, without
// falling back to the bucket. Probe decisions use it so a bucket-level result
// never stands in for a folder that a prefix-scoped grant may treat differently.
func (s *sessionAccess) Exact(bucket, prefix string, c capability) accessEntry {
	if s == nil {
		return accessEntry{}
	}
	return s.entries[normalize(bucket, prefix, c)]
}

// State returns the state, source and reason for c in bucket/prefix.
func (s *sessionAccess) State(bucket, prefix string, c capability) (accessState, accessSource, string) {
	e := s.Lookup(bucket, prefix, c)
	return e.state, e.source, e.reason
}

// levelLabel is the user-facing name of an s3m permission level.
func levelLabel(level model.PermissionLevel) string {
	switch level {
	case model.PermRead:
		return "Read"
	case model.PermReadWrite:
		return "Read + Write"
	case model.PermReadWriteDelete:
		return "Read + Write + Delete"
	}
	return string(level)
}

// policyGrants lists what an s3m permission level allows.
func policyGrants(level model.PermissionLevel) map[capability]bool {
	grants := map[capability]bool{capListFiles: true, capDownload: true, capShare: true}
	if level == model.PermReadWrite || level == model.PermReadWriteDelete {
		grants[capUpload], grants[capNewFolder] = true, true
	}
	if level == model.PermReadWriteDelete {
		grants[capDelete] = true
	}
	return grants
}

// RecordPolicy records the caller's own s3m policy. It is authoritative for
// what it grants only: another inline, managed or group policy may grant
// more, so a capability the level does not include stays unknown and is
// probed or learned on use like any other.
func (s *sessionAccess) RecordPolicy(accesses []model.BucketAccess) {
	if s == nil {
		return
	}
	for _, a := range accesses {
		s.policyLevels[a.Bucket] = a.Permission
		for _, c := range probeCapabilities {
			if policyGrants(a.Permission)[c] {
				s.Record(a.Bucket, "", c, stateAllowed, sourcePolicy, levelLabel(a.Permission))
			}
		}
	}
}

// PolicyLevel returns the bucket's level in the caller's own s3m policy.
func (s *sessionAccess) PolicyLevel(bucket string) (model.PermissionLevel, bool) {
	if s == nil {
		return "", false
	}
	level, ok := s.policyLevels[bucket]
	return level, ok
}

// ObserveSuccess records that an action worked.
func (s *sessionAccess) ObserveSuccess(bucket, prefix string, caps ...capability) {
	for _, c := range caps {
		s.Record(bucket, prefix, c, stateAllowed, sourceObserved, "")
	}
}

// ObserveError records a classified denial against every capability that
// needs the denied action, plus what follows from it. Other failures make
// no claim.
func (s *sessionAccess) ObserveError(bucket, prefix string, err error) {
	if s == nil {
		return
	}
	if errors.Is(err, awsClient.ErrIAMAccessDenied) {
		// ListManagedUsers returns the bare sentinel for a denied iam:ListUsers.
		s.Record("", "", capManageUsers, stateDenied, sourceDeduced, "iam:ListUsers")
		return
	}
	f := awsClient.Explain(err)
	if f == nil || f.Kind != awsClient.KindDenied || f.Action == "" {
		return
	}
	switch f.Action {
	case "s3:ListAllMyBuckets":
		s.Record("", "", capListBuckets, stateDenied, sourceDeduced, f.Action)
		return
	case "iam:ListUsers":
		s.Record("", "", capManageUsers, stateDenied, sourceDeduced, f.Action)
		return
	case "s3:GetBucketPolicy":
		// s3m reads the policy before changing it.
		s.Record(bucket, "", capChangePublic, stateDenied, sourceDeduced, "bucket policy not readable")
	}
	for _, c := range capabilitiesFor(f.Action) {
		s.Record(bucket, prefix, c, stateDenied, sourceObserved, f.Action)
	}
}

// needsProbe reports whether the folder has not been probed this session.
func (s *sessionAccess) needsProbe(bucket, prefix string) bool {
	return s != nil && !s.probed[folderKey{bucket, prefix}]
}

func (s *sessionAccess) markProbed(bucket, prefix string) {
	if s != nil {
		s.probed[folderKey{bucket, prefix}] = true
	}
}

// forgetProbe lets the next listing of the folder probe again (r).
func (s *sessionAccess) forgetProbe(bucket, prefix string) {
	if s != nil {
		delete(s.probed, folderKey{bucket, prefix})
	}
}

// accessSummary is the header's one-word view of the current scope.
type accessSummary struct {
	label  string // "Read + Write", "limited", "full", or empty
	bucket string // set with a policy level
}

func (a accessSummary) String() string {
	if a.bucket != "" {
		return a.label + " · " + a.bucket
	}
	return a.label
}

// Summary describes access in bucket (account-level when bucket is empty):
// the s3m policy level when nothing contradicts it, "limited" when any denial
// is known, "full" when every probed capability is allowed, otherwise empty.
func (s *sessionAccess) Summary(bucket, prefix string) accessSummary {
	if s == nil {
		return accessSummary{}
	}
	if bucket == "" {
		for _, c := range accountCapabilities {
			if st, _, _ := s.State("", "", c); st == stateDenied {
				return accessSummary{label: "limited"}
			}
		}
		return accessSummary{}
	}
	if level, ok := s.policyLevels[bucket]; ok {
		for c := range policyGrants(level) {
			if s.deniedAnywhere(bucket, c) {
				return accessSummary{label: "limited"}
			}
		}
		return accessSummary{label: levelLabel(level), bucket: bucket}
	}
	for _, c := range bucketCapabilities {
		if s.deniedAnywhere(bucket, c) {
			return accessSummary{label: "limited"}
		}
	}
	for _, c := range probeCapabilities {
		if st, _, _ := s.State(bucket, prefix, c); st != stateAllowed {
			return accessSummary{}
		}
	}
	return accessSummary{label: "full"}
}

// deniedAnywhere reports whether c is denied in bucket at any folder.
func (s *sessionAccess) deniedAnywhere(bucket string, c capability) bool {
	for key := range s.entries {
		if key.bucket == bucket && key.cap == c {
			if st, _, _ := s.State(bucket, key.prefix, c); st == stateDenied {
				return true
			}
		}
	}
	return false
}
