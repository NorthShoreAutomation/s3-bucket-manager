package tui

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// Eager checks fill in what the credentials may do before the user tries:
// opening a bucket checks its root, moving onto a folder in Files checks that
// folder after a short pause, and the bucket list checks list access for
// every bucket. Every check is read-only or a side-effect-free probe (see
// internal/aws/probe.go), runs in the background, at most checkConcurrency at
// a time, and at most once per {bucket, prefix, capability} per session
// unless r forgets the folder. Checks are off with --no-probe, with a custom
// S3 endpoint and after a probe anomaly. A profile switch cancels the checks
// still waiting and drops the answers of those already sent.

const (
	// checkConcurrency bounds the checks in flight.
	checkConcurrency = 4
	// checkTimeout bounds each check.
	checkTimeout = 30 * time.Second
	// focusCheckMaxKeys is how many keys a folder check lists to find a file
	// for the Download probe.
	focusCheckMaxKeys = 50
)

// focusCheckDelay is the pause after moving onto a folder before checking it.
var focusCheckDelay = 300 * time.Millisecond

// checker runs eager checks with bounded concurrency for one session.
type checker struct {
	sem    chan struct{}
	ctx    context.Context
	cancel context.CancelFunc
}

func newChecker() *checker {
	ctx, cancel := context.WithCancel(context.Background())
	return &checker{sem: make(chan struct{}, checkConcurrency), ctx: ctx, cancel: cancel}
}

// stop cancels the checks still waiting or running.
func (c *checker) stop() {
	if c != nil {
		c.cancel()
	}
}

// run returns a command that waits for a free slot, then calls fn with a
// context bounded by checkTimeout. After stop it returns nil. A panic in
// fn is recorded for Run to report (see panicGuard).
func (c *checker) run(fn func(ctx context.Context) tea.Msg) tea.Cmd {
	return func() tea.Msg {
		defer recordCommandPanic()
		parent := context.Background()
		if c != nil {
			parent = c.ctx
			select {
			case c.sem <- struct{}{}:
				defer func() { <-c.sem }()
			case <-c.ctx.Done():
				return nil
			}
		}
		ctx, cancel := context.WithTimeout(parent, checkTimeout)
		defer cancel()
		msg := fn(ctx)
		if parent.Err() != nil {
			return nil
		}
		return msg
	}
}

// probeOutcome is one check's answer; ran is false when it was not sent.
type probeOutcome struct {
	ran, allowed, known bool
}

func (o probeOutcome) state() accessState {
	if !o.ran || !o.known {
		return stateUnknown
	}
	if o.allowed {
		return stateAllowed
	}
	return stateDenied
}

// probeResultMsg carries a folder's checks. list is set when the check
// listed the folder itself (a focus check); noFile when no file was found
// for the Download probe; uploadSkipped when Upload could not be probed
// because Download is not known to be allowed; uploadUnsure when the upload
// probe was refused but reads in the folder could not be confirmed, so the
// refusal may be a read denial.
type probeResultMsg struct {
	bucket, prefix                      string
	list, download, upload, delete      probeOutcome
	noFile, uploadSkipped, uploadUnsure bool
	pending                             []capability
}

// listCheckMsg carries a bucket-list check of one bucket.
type listCheckMsg struct {
	bucket  string
	outcome probeOutcome
}

// folderFocusMsg fires focusCheckDelay after the cursor moved onto a folder.
// Only the latest one counts.
type folderFocusMsg struct {
	id             uint64
	bucket, prefix string
}

// checksEnabled reports whether eager checks may be sent.
func (m bucketsModel) checksEnabled() bool {
	return m.client != nil && m.client.S3 != nil && m.client.ProbesEnabled()
}

// recordProbes stores a folder's check answers. Delete is left unknown
// rather than denied when Download is denied: a key with s3:DeleteObject but
// without s3:GetObject may be refused the conditional delete (unverified).
// Upload and New folder are left unknown rather than denied when the upload
// probe's refusal may be a read denial: the check could not confirm reads,
// or Download in the folder is known denied by now.
func (s *sessionAccess) recordProbes(msg probeResultMsg) {
	if s == nil {
		return
	}
	s.setChecking(msg.bucket, msg.prefix, false, msg.pending...)
	s.record(msg.bucket, msg.prefix, capListFiles, msg.list.state(), sourceProbe, "")
	for c, o := range map[capability]probeOutcome{capDownload: msg.download, capShare: msg.download} {
		s.record(msg.bucket, msg.prefix, c, o.state(), sourceProbe, "")
	}
	upload := msg.upload.state()
	if upload == stateDenied && (msg.uploadUnsure || s.lookup(msg.bucket, msg.prefix, capDownload).state == stateDenied) {
		s.setNote(msg.bucket, msg.prefix, capUpload, noteReadsDenied)
		s.setNote(msg.bucket, msg.prefix, capNewFolder, noteReadsDenied)
	} else {
		s.record(msg.bucket, msg.prefix, capUpload, upload, sourceProbe, "")
		s.record(msg.bucket, msg.prefix, capNewFolder, upload, sourceProbe, "")
	}
	if msg.noFile {
		s.setNote(msg.bucket, msg.prefix, capDownload, noteNoFile)
		s.setNote(msg.bucket, msg.prefix, capShare, noteNoFile)
	}
	if msg.uploadSkipped {
		s.setNote(msg.bucket, msg.prefix, capUpload, noteNeedsWriting)
		s.setNote(msg.bucket, msg.prefix, capNewFolder, noteNeedsWriting)
	}
	del := msg.delete.state()
	if download := s.lookup(msg.bucket, msg.prefix, capDownload).state; del == stateDenied && download == stateDenied {
		s.setNote(msg.bucket, msg.prefix, capDelete, noteNeedsWriting)
		return
	}
	s.record(msg.bucket, msg.prefix, capDelete, del, sourceProbe, "")
}

// probeFolder returns the checks for a folder that just listed successfully.
func (m bucketsModel) probeFolder(bucket bucketItem, prefix string, items []awsClient.BrowseItem) tea.Cmd {
	file := ""
	for _, item := range items {
		if !item.IsFolder && item.Key != "" {
			file = item.Key
			break
		}
	}
	return m.checkFolder(bucket, prefix, true, file)
}

// checkFolder returns the checks for a folder, each sent at most once per
// session. listed says the folder has just listed successfully, with file the
// first file in it, if any; otherwise the check lists the folder first to
// find one, and sends no probe when the listing fails.
//
// Capabilities the s3m policy grants are not probed. Download needs a
// listed file. Upload is probed only when Download is known allowed, from the
// record or from the Download probe just sent: its If-Match request needs
// read permission, so a write-only key would be denied falsely. Otherwise
// Upload stays unknown and is learned on first use. Only a Download result
// for this exact folder counts, or a Download the s3m policy grants.
//
// A refused upload probe is a denial only when reads in the folder were
// confirmed by a request: the Download probe just sent, or a probed or
// observed Download in this folder. A Download known only from the s3m
// policy does not confirm it, since another policy may deny reads here: the
// check then reads the listed file once (HeadObject, read-only), and if
// that is refused too, or there is no file, Upload stays unknown.
func (m bucketsModel) checkFolder(bucket bucketItem, prefix string, listed bool, file string) tea.Cmd {
	if !m.checksEnabled() || m.access == nil {
		return nil
	}
	// Only a grant skips the probe: the s3m policy is authoritative for what
	// it allows, never for what it leaves out.
	byPolicy := func(c capability) bool {
		e := m.access.lookup(bucket.name, prefix, c)
		return e.source == sourcePolicy && e.state == stateAllowed
	}
	// Only a Download result for this exact folder counts: a bucket-level
	// result could hide a prefix-scoped denial and cause a false Upload denial.
	downloadEntry := m.access.exact(bucket.name, prefix, capDownload)
	downloadKnown := downloadEntry.state
	// Reads here were confirmed by a request, not just granted by the policy.
	readConfirmed := downloadKnown == stateAllowed && downloadEntry.source != sourcePolicy
	// A Download the s3m policy grants counts too: the policy grants it
	// bucket-wide, and its probe is skipped, so no folder result follows.
	downloadOK := downloadKnown == stateAllowed || byPolicy(capDownload)
	runList := !listed && m.access.claim(bucket.name, prefix, capListFiles)
	if !listed && !runList {
		// Listed before: a later listing of the folder runs its probes.
		return nil
	}
	wantDownload := !byPolicy(capDownload) && !m.access.isClaimed(bucket.name, prefix, capDownload)
	runDownload := wantDownload && (file != "" || !listed)
	wantUpload := !byPolicy(capUpload) && !m.access.isClaimed(bucket.name, prefix, capUpload)
	runUpload := wantUpload && (runDownload || downloadOK)
	runDelete := !byPolicy(capDelete) && !m.access.isClaimed(bucket.name, prefix, capDelete)
	// Say now why a check that can't run is impossible.
	if listed && wantDownload && file == "" && downloadKnown == stateUnknown {
		m.access.setNote(bucket.name, prefix, capDownload, noteNoFile)
		m.access.setNote(bucket.name, prefix, capShare, noteNoFile)
	}
	if wantUpload && !runUpload {
		m.access.setNote(bucket.name, prefix, capUpload, noteNeedsWriting)
		m.access.setNote(bucket.name, prefix, capNewFolder, noteNeedsWriting)
	}
	if !runList && !runDownload && !runUpload && !runDelete {
		return nil
	}
	var pending []capability
	if runList {
		pending = append(pending, capListFiles)
	}
	if runDownload {
		m.access.claim(bucket.name, prefix, capDownload)
		m.access.claim(bucket.name, prefix, capShare)
		pending = append(pending, capDownload, capShare)
	}
	if runUpload {
		m.access.claim(bucket.name, prefix, capUpload)
		m.access.claim(bucket.name, prefix, capNewFolder)
		pending = append(pending, capUpload, capNewFolder)
	}
	if runDelete {
		m.access.claim(bucket.name, prefix, capDelete)
		pending = append(pending, capDelete)
	}
	m.access.setChecking(bucket.name, prefix, true, pending...)
	client := m.client
	return m.checks.run(func(ctx context.Context) tea.Msg {
		result := probeResultMsg{bucket: bucket.name, prefix: prefix, pending: pending}
		if runList {
			allowed, known, found, _ := client.CheckList(ctx, bucket.name, prefix, bucket.region, focusCheckMaxKeys)
			result.list = probeOutcome{ran: true, allowed: allowed, known: known}
			if !known || !allowed {
				return result
			}
			file = found
		}
		downloadAllowed := downloadOK
		if runDownload && file == "" {
			result.noFile = true
		}
		if runDownload && file != "" {
			allowed, known, _ := client.ProbeDownload(ctx, bucket.name, file, bucket.region)
			result.download = probeOutcome{ran: true, allowed: allowed, known: known}
			downloadAllowed = known && allowed
			readConfirmed = downloadAllowed
		}
		if runUpload && downloadAllowed {
			allowed, known, _ := client.ProbeUpload(ctx, bucket.name, prefix, bucket.region)
			if known && !allowed && !readConfirmed {
				// The refusal may be a read denial: confirm reads first.
				if file != "" {
					ok, okKnown, _ := client.ProbeDownload(ctx, bucket.name, file, bucket.region)
					readConfirmed = ok && okKnown
				}
				result.uploadUnsure = !readConfirmed
			}
			result.upload = probeOutcome{ran: true, allowed: allowed, known: known}
		} else if wantUpload {
			result.uploadSkipped = true
		}
		if runDelete {
			allowed, known, _ := client.ProbeDelete(ctx, bucket.name, prefix, bucket.region)
			result.delete = probeOutcome{ran: true, allowed: allowed, known: known}
		}
		return result
	})
}

// checkBucketList checks list access for the buckets on screen plus one
// page below, once per session each: one ListObjectsV2 with MaxKeys=1 per
// bucket whose region is known. A bucket the s3m policy already covers
// needs no check. Rows further down are checked as they scroll into view,
// so an account with hundreds of buckets does not send hundreds of
// requests; a row not checked yet shows nothing in ACCESS.
func (m bucketsModel) checkBucketList() tea.Cmd {
	if !m.checksEnabled() || m.access == nil {
		return nil
	}
	rows := m.visibleRows()
	start, _ := m.list.window(len(m.items), rows)
	end := min(len(m.items), start+2*rows)
	var cmds []tea.Cmd
	for _, b := range m.items[start:end] {
		if b.region == "" || b.name == "" {
			continue
		}
		if _, ok := m.access.policyLevel(b.name); ok {
			continue
		}
		if !m.access.claim(b.name, "", capListFiles) {
			continue
		}
		m.access.setChecking(b.name, "", true, capListFiles)
		client, name, region := m.client, b.name, b.region
		cmds = append(cmds, m.checks.run(func(ctx context.Context) tea.Msg {
			allowed, known, _, _ := client.CheckList(ctx, name, "", region, 1)
			return listCheckMsg{bucket: name, outcome: probeOutcome{ran: true, allowed: allowed, known: known}}
		}))
	}
	return tea.Batch(cmds...)
}

// filterPauseMsg fires focusCheckDelay after the bucket filter changed.
type filterPauseMsg struct{ id uint64 }

// scheduleFilterCheck starts the pause before checking the rows a bucket
// filter shows. Each change makes earlier pauses stale, so typing a filter
// checks only the rows shown where it stops, not every result on the way.
func (m *bucketsModel) scheduleFilterCheck() tea.Cmd {
	id := m.filterPause.next()
	if !m.checksEnabled() {
		return nil
	}
	return tea.Tick(focusCheckDelay, func(time.Time) tea.Msg { return filterPauseMsg{id: id} })
}

// scheduleFocusCheck starts the pause before checking the folder under the
// cursor. Any move makes earlier pauses stale.
func (m *bucketsModel) scheduleFocusCheck() tea.Cmd {
	id := m.focusPause.next()
	if !m.checksEnabled() || m.files.list.cursor < 0 || m.files.list.cursor >= len(m.files.items) {
		return nil
	}
	item := m.files.items[m.files.list.cursor]
	bucket := m.currentBucketName()
	if !item.IsFolder || m.access.isClaimed(bucket, item.Key, capListFiles) {
		return nil
	}
	return tea.Tick(focusCheckDelay, func(time.Time) tea.Msg {
		return folderFocusMsg{id: id, bucket: bucket, prefix: item.Key}
	})
}

// focusCheck runs the checks for the folder the cursor rested on, unless the
// cursor moved since.
func (m bucketsModel) focusCheck(msg folderFocusMsg) tea.Cmd {
	if !m.focusPause.current(msg.id) || m.mode != bucketDetail || m.open.tab != tabFiles {
		return nil
	}
	if m.files.list.cursor < 0 || m.files.list.cursor >= len(m.files.items) || m.currentBucketName() != msg.bucket {
		return nil
	}
	if item := m.files.items[m.files.list.cursor]; !item.IsFolder || item.Key != msg.prefix {
		return nil
	}
	return m.checkFolder(m.currentItem(), msg.prefix, false, "")
}
