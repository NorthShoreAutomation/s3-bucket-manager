package tui

import (
	"errors"
	"strings"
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

// probeCapability reports whether eager checks can settle c.
func probeCapability(c capability) bool {
	for _, p := range probeCapabilities {
		if p == c {
			return true
		}
	}
	return false
}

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
	return "unknown"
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

// sessionAccess records what the current credentials may do, learned from
// the caller's own s3m policy, probes, deductions and observed results. One
// instance is shared by pointer between App and its sub-models and is only
// written from Update, like the request counters.
type sessionAccess struct {
	entries      map[accessKey]accessEntry
	policyLevels map[string]model.PermissionLevel
	// claimed marks each {bucket, prefix, capability} an eager check has
	// been sent for this session; r forgets a folder's claims.
	claimed map[accessKey]bool
	// checking marks checks on their way; the screens show "checking…".
	checking map[accessKey]bool
	// notes say why a capability that stays unknown could not be checked.
	notes map[accessKey]string
	now   func() time.Time
}

func newSessionAccess() *sessionAccess {
	return &sessionAccess{
		entries:      map[accessKey]accessEntry{},
		policyLevels: map[string]model.PermissionLevel{},
		claimed:      map[accessKey]bool{},
		checking:     map[accessKey]bool{},
		notes:        map[accessKey]string{},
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

// record stores a result unless a result from a stronger source is already
// stored for the same key. A result from the same source replaces the old one.
func (s *sessionAccess) record(bucket, prefix string, c capability, state accessState, source accessSource, reason string) {
	if s == nil || state == stateUnknown {
		return
	}
	key := normalize(bucket, prefix, c)
	next := accessEntry{state: state, source: source, reason: reason, at: s.now()}
	if old, ok := s.entries[key]; ok && old.source != source && old.beats(next) {
		// An observed success always replaces a denial, whatever its
		// source: the action just worked here.
		if source != sourceObserved || state != stateAllowed || old.state != stateDenied {
			return
		}
	}
	s.entries[key] = next
}

// lookup returns the result for c in bucket/prefix, falling back from the
// exact prefix to the bucket, then to unknown. A bucket-level result from a
// stronger source wins over a weaker folder result, except a success
// observed in the folder itself.
func (s *sessionAccess) lookup(bucket, prefix string, c capability) accessEntry {
	if s == nil {
		return accessEntry{}
	}
	key := normalize(bucket, prefix, c)
	exact := s.entries[key]
	if key.prefix == "" {
		return exact
	}
	// The action just worked in this folder: a prefix-scoped grant can
	// allow here what the bucket root denies.
	if exact.source == sourceObserved && exact.state == stateAllowed {
		return exact
	}
	key.prefix = ""
	wide := s.entries[key]
	if wide.beats(exact) && (exact.state == stateUnknown || wide.source != exact.source) {
		return wide
	}
	return exact
}

// exact returns the result recorded for c at exactly bucket/prefix, without
// falling back to the bucket. Probe decisions use it so a bucket-level result
// never stands in for a folder that a prefix-scoped grant may treat differently.
func (s *sessionAccess) exact(bucket, prefix string, c capability) accessEntry {
	if s == nil {
		return accessEntry{}
	}
	return s.entries[normalize(bucket, prefix, c)]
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

// recordPolicy records the caller's own s3m policy. It is authoritative for
// what it grants only: another inline, managed or group policy may grant
// more, so a capability the level does not include stays unknown and is
// probed or learned on use like any other.
func (s *sessionAccess) recordPolicy(accesses []model.BucketAccess) {
	if s == nil {
		return
	}
	for _, a := range accesses {
		s.policyLevels[a.Bucket] = a.Permission
		for _, c := range probeCapabilities {
			if policyGrants(a.Permission)[c] {
				s.record(a.Bucket, "", c, stateAllowed, sourcePolicy, levelLabel(a.Permission))
			}
		}
	}
}

// policyLevel returns the bucket's level in the caller's own s3m policy.
func (s *sessionAccess) policyLevel(bucket string) (model.PermissionLevel, bool) {
	if s == nil {
		return "", false
	}
	level, ok := s.policyLevels[bucket]
	return level, ok
}

// observeSuccess records that an action worked.
func (s *sessionAccess) observeSuccess(bucket, prefix string, caps ...capability) {
	for _, c := range caps {
		s.record(bucket, prefix, c, stateAllowed, sourceObserved, "")
	}
}

// observeError records a classified denial against every capability that
// needs the denied action, plus what follows from it. Other failures make
// no claim.
func (s *sessionAccess) observeError(bucket, prefix string, err error) {
	if s == nil {
		return
	}
	if errors.Is(err, awsClient.ErrIAMAccessDenied) {
		// ListManagedUsers wraps a denied iam:ListUsers in this sentinel
		// (with the AWS error as cause), so it is matched before Explain.
		s.record("", "", capManageUsers, stateDenied, sourceDeduced, "iam:ListUsers")
		return
	}
	f := awsClient.Explain(err)
	if f == nil || f.Kind != awsClient.KindDenied || f.Action == "" {
		return
	}
	switch f.Action {
	case "s3:ListAllMyBuckets":
		s.record("", "", capListBuckets, stateDenied, sourceDeduced, f.Action)
		return
	case "iam:ListUsers":
		s.record("", "", capManageUsers, stateDenied, sourceDeduced, f.Action)
		return
	case "s3:GetBucketPolicy":
		// s3m reads the policy before changing it.
		s.record(bucket, "", capChangePublic, stateDenied, sourceDeduced, "bucket policy not readable")
	}
	for _, c := range capabilitiesFor(f.Action) {
		s.record(bucket, prefix, c, stateDenied, sourceObserved, f.Action)
	}
	if f.Action == "s3:GetObject" {
		s.doubtUploadProbe(bucket, prefix)
	}
}

// doubtUploadProbe drops a probed Upload and New folder denial in
// bucket/prefix once reads there are seen denied: the upload probe needs
// read permission, so its refusal may have been the read denial. An
// observed write denial stays.
func (s *sessionAccess) doubtUploadProbe(bucket, prefix string) {
	for _, c := range []capability{capUpload, capNewFolder} {
		key := normalize(bucket, prefix, c)
		if e := s.entries[key]; e.source == sourceProbe && e.state == stateDenied {
			delete(s.entries, key)
			s.setNote(bucket, prefix, c, noteReadsDenied)
		}
	}
}

// claim reports whether c in bucket/prefix has not been checked this
// session, and marks it checked. Each {bucket, prefix, capability} is checked
// at most once per session unless r forgets the folder.
func (s *sessionAccess) claim(bucket, prefix string, c capability) bool {
	if s == nil {
		return false
	}
	key := accessKey{bucket: bucket, prefix: prefix, cap: c}
	if s.claimed[key] {
		return false
	}
	s.claimed[key] = true
	return true
}

// isClaimed reports whether c in bucket/prefix has been checked this session.
func (s *sessionAccess) isClaimed(bucket, prefix string, c capability) bool {
	return s != nil && s.claimed[accessKey{bucket: bucket, prefix: prefix, cap: c}]
}

// forgetProbe lets the folder be checked again (r).
func (s *sessionAccess) forgetProbe(bucket, prefix string) {
	if s == nil {
		return
	}
	for key := range s.claimed {
		if key.bucket == bucket && key.prefix == prefix {
			delete(s.claimed, key)
			delete(s.notes, key)
		}
	}
}

// setChecking marks checks of caps in bucket/prefix as on their way (on) or
// answered.
func (s *sessionAccess) setChecking(bucket, prefix string, on bool, caps ...capability) {
	if s == nil {
		return
	}
	for _, c := range caps {
		key := accessKey{bucket: bucket, prefix: prefix, cap: c}
		if on {
			s.checking[key] = true
		} else {
			delete(s.checking, key)
		}
	}
}

// anyChecking reports whether any check in bucket (any bucket when bucket
// is empty) is on its way.
func (s *sessionAccess) anyChecking(bucket string) bool {
	if s == nil {
		return false
	}
	for key := range s.checking {
		if bucket == "" || key.bucket == bucket {
			return true
		}
	}
	return false
}

// setNote records why c in bucket/prefix could not be checked.
func (s *sessionAccess) setNote(bucket, prefix string, c capability, note string) {
	if s != nil {
		s.notes[accessKey{bucket: bucket, prefix: prefix, cap: c}] = note
	}
}

// Untestable notes: why a check was impossible, instead of a vague unknown.
const (
	noteNoFile       = "No file here to test — known after the first download"
	noteNeedsWriting = "Can't test without writing — known after first use"
	noteReadsDenied  = "Test refused, maybe because reading here is denied — known after first use"
	noteChecksOff    = "checks are off for this session"
)

// accessView is what the screens show for one capability.
type accessView struct {
	entry    accessEntry
	checking bool   // a check of exactly this folder is on its way
	note     string // why an unknown capability could not be checked
}

// view returns what to show for c in bucket/prefix: the recorded result, or
// "checking…" while a check runs, or why it stays unknown.
func (s *sessionAccess) view(bucket, prefix string, c capability) accessView {
	v := accessView{entry: s.lookup(bucket, prefix, c)}
	if s == nil {
		return v
	}
	key := accessKey{bucket: bucket, prefix: prefix, cap: c}
	// A folder's own check outranks what it would inherit from the bucket.
	v.checking = s.checking[key] && s.exact(bucket, prefix, c).state == stateUnknown
	if v.entry.state == stateUnknown {
		v.note = s.notes[key]
	}
	return v
}

// summaryTone is how the top bar colours an access summary. Colour is
// never the only signal: the words say the same.
type summaryTone int

const (
	toneDim      summaryTone = iota // facts about the key, or checking
	toneGood                        // everything granted works
	toneReadOnly                    // read-only
	toneWarn                        // something granted is denied, or nothing is known allowed
)

// accessSummary is the top bar's short view of the current scope: inside a
// bucket, what these credentials may do in it ("Read + Write (no delete)");
// outside, what the key is ("12 buckets · admin").
type accessSummary struct {
	label string
	tone  summaryTone
}

func (a accessSummary) String() string { return a.label }

// missingWords name a capability the summary says is missing.
var missingWords = map[capability]string{capDownload: "no download", capUpload: "no upload", capDelete: "no delete"}

// summary describes what these credentials may do in bucket, at prefix:
// the s3m policy level, else (or once more than that level is known allowed)
// the level the checks found, with what is missing in brackets, or "checking…" while checks run. Empty outside a
// bucket and when nothing is known.
func (s *sessionAccess) summary(bucket, prefix string) accessSummary {
	if s == nil || bucket == "" {
		return accessSummary{}
	}
	withMissing := func(label string, missing []string) string {
		if len(missing) == 0 {
			return label
		}
		return label + " (" + strings.Join(missing, ", ") + ")"
	}
	state := func(c capability) accessState { return s.lookup(bucket, prefix, c).state }
	// The s3m policy is a floor, not a ceiling: another policy may grant
	// more. Once something beyond its level is known allowed here, the
	// checks describe the bucket instead.
	level, ok := s.policyLevels[bucket]
	if ok {
		grants := policyGrants(level)
		for _, c := range []capability{capUpload, capDelete} {
			if !grants[c] && state(c) == stateAllowed {
				ok = false
			}
		}
	}
	if ok {
		grants := policyGrants(level)
		var missing []string
		for _, c := range []capability{capDownload, capUpload, capDelete} {
			if grants[c] && s.deniedAnywhere(bucket, c) {
				missing = append(missing, missingWords[c])
			}
		}
		if listDenied := s.deniedAnywhere(bucket, capListFiles); listDenied {
			missing = append(missing, "no listing")
		}
		label := withMissing(levelLabel(level), missing)
		switch {
		case len(missing) > 0:
			return accessSummary{label: label, tone: toneWarn}
		case level == model.PermRead:
			return accessSummary{label: label, tone: toneReadOnly}
		}
		return accessSummary{label: label, tone: toneGood}
	}
	if s.anyChecking(bucket) {
		return accessSummary{label: "checking…", tone: toneDim}
	}
	read, write := state(capDownload) == stateAllowed, state(capUpload) == stateAllowed
	var label string
	var missing []string
	switch {
	case read && write:
		label = "Read + Write"
		if state(capDelete) == stateDenied {
			missing = append(missing, missingWords[capDelete])
		}
	case read:
		label = "Read"
		if state(capUpload) == stateDenied {
			missing = append(missing, missingWords[capUpload])
		}
	case write:
		label = "Write"
		if state(capDownload) == stateDenied {
			missing = append(missing, missingWords[capDownload])
		}
	case state(capListFiles) == stateAllowed:
		label = "List only"
	}
	if label == "" {
		for _, c := range []capability{capListFiles, capDownload, capUpload, capDelete} {
			if state(c) == stateDenied {
				return accessSummary{label: "not permitted", tone: toneWarn}
			}
		}
		return accessSummary{}
	}
	label = withMissing(label, missing)
	switch {
	case read && write:
		return accessSummary{label: label, tone: toneGood}
	case read:
		return accessSummary{label: label, tone: toneReadOnly}
	}
	return accessSummary{label: label, tone: toneWarn}
}

// deniedAnywhere reports whether c is denied in bucket at any folder.
func (s *sessionAccess) deniedAnywhere(bucket string, c capability) bool {
	for key := range s.entries {
		if key.bucket == bucket && key.cap == c {
			if s.lookup(bucket, key.prefix, c).state == stateDenied {
				return true
			}
		}
	}
	return false
}
