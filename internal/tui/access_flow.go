package tui

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/model"
)

// ownAccessMsg carries the caller's own s3m policy, read once at startup.
type ownAccessMsg struct {
	access awsClient.OwnAccess
	err    error
}

// recentLoadedMsg carries the remembered buckets for this account and profile.
type recentLoadedMsg struct {
	buckets []recentBucket
}

// bucketRegionMsg carries a region resolved in the background.
type bucketRegionMsg struct {
	name, region string
}

// bucketOpenResolvedMsg opens a bucket typed into "Open bucket by name"
// once its region is known.
type bucketOpenResolvedMsg struct {
	name, region string
}

// probeOutcome is one probe's answer; ran is false when it was not sent.
type probeOutcome struct {
	ran, allowed, known bool
}

// probeResultMsg carries the probes run after a folder listing.
type probeResultMsg struct {
	bucket, prefix           string
	download, upload, delete probeOutcome
}

// loadOwnAccess reads the caller's own s3m policy. ErrOwnAccessUnavailable
// (roles, federated users, denied self-read) makes no claims.
func loadOwnAccess(client *awsClient.Client) tea.Cmd {
	if client == nil {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		access, err := client.OwnAccess(ctx)
		return ownAccessMsg{access: access, err: err}
	}
}

// loadRecentBuckets reads the remembered buckets for the client's account and
// profile.
func loadRecentBuckets(client *awsClient.Client) tea.Cmd {
	if client == nil || client.Account == "" {
		return nil
	}
	account, profile := client.Account, client.Profile
	return func() tea.Msg { return recentLoadedMsg{buckets: loadRecent(account, profile)} }
}

// learn updates the session access record from a result message. It runs in
// App.Update before the message is dispatched, so the sub-models still show
// the bucket and folder the result belongs to.
func (a *App) learn(msg tea.Msg) {
	s := a.access
	if s == nil {
		return
	}
	bucket, prefix := a.buckets.currentBucketName(), a.buckets.browsePrefix
	or := func(value, fallback string) string {
		if value != "" {
			return value
		}
		return fallback
	}
	switch msg := msg.(type) {
	case ownAccessMsg:
		if msg.err == nil && msg.access.Managed {
			s.RecordPolicy(msg.access.Buckets)
		}
	case probeResultMsg:
		s.recordProbes(msg)
	case bucketsLoadedMsg:
		s.ObserveSuccess("", "", capListBuckets)
	case browseLoadedMsg:
		// The folder listing is the List files probe.
		s.Record(or(msg.bucket, bucket), msg.prefix, capListFiles, stateAllowed, sourceProbe, "")
	case browseFolderCreatedMsg:
		s.ObserveSuccess(bucket, prefix, capNewFolder)
	case uploadDoneMsg, urlUploadDoneMsg:
		s.ObserveSuccess(bucket, prefix, capUpload)
	case downloadDoneMsg:
		s.ObserveSuccess(bucket, prefix, capDownload)
	case operationDoneMsg:
		s.ObserveSuccess(or(msg.bucket, bucket), or(msg.prefix, prefix), msg.caps...)
	case bucketDeleteCompleteMsg:
		s.ObserveSuccess("", "", capDeleteBucket)
	case bucketAccessUpdatedMsg, accessUpdatedMsg:
		s.ObserveSuccess("", "", capManageUsers)
	case prefixesLoadedMsg:
		s.ObserveSuccess(msg.bucket, "", capListFiles)
		if msg.policyErr != nil {
			s.ObserveError(msg.bucket, "", msg.policyErr)
		} else if msg.known && a.buckets.currentItem().name == msg.bucket && a.buckets.currentItem().accessKnown {
			s.ObserveSuccess(msg.bucket, "", capReadPublic)
		}
	case directBucketMetadataLoadedMsg:
		for _, err := range []error{msg.listErr, msg.statsErr, msg.publicErr} {
			s.ObserveError(msg.bucket.name, "", err)
		}
		if msg.publicErr == nil && msg.bucket.accessKnown && a.buckets.currentItem().name == msg.bucket.name && a.buckets.currentItem().policyKnown {
			s.ObserveSuccess(msg.bucket.name, "", capReadPublic)
		}
	case bucketUsersLoadedMsg:
		s.ObserveError(msg.bucket, "", msg.err)
	case bucketErrorMsg:
		s.ObserveError(or(msg.bucket, bucket), or(msg.prefix, prefix), msg.err)
		if f := awsClient.Explain(msg.err); msg.kind == "browse" && f != nil && f.Kind == awsClient.KindDenied {
			s.Record(or(msg.bucket, bucket), msg.prefix, capListFiles, stateDenied, sourceProbe, f.Action)
		}
	case urlUploadErrMsg:
		s.ObserveError(bucket, prefix, msg.Err)
	case sharePreparedMsg:
		s.ObserveError(bucket, prefix, msg.err)
	case shareGeneratedMsg:
		// Signing is local: success proves nothing about s3:GetObject.
		s.ObserveError(bucket, prefix, msg.err)
	case usersResultMsg:
		if msg.err != nil {
			s.ObserveError("", "", msg.err)
			return
		}
		switch msg.kind {
		case "create":
			s.ObserveSuccess("", "", capManageUsers, capManageKeys)
		case "delete", "permission":
			s.ObserveSuccess("", "", capManageUsers)
		case "new-key", "key-change":
			s.ObserveSuccess("", "", capManageKeys)
		case "buckets":
			s.ObserveSuccess("", "", capListBuckets)
		}
	}
}

// recordProbes stores probe answers. Delete is left unknown rather than
// denied when Download is denied: a key with s3:DeleteObject but without
// s3:GetObject may be refused the conditional delete (unverified).
func (s *sessionAccess) recordProbes(msg probeResultMsg) {
	state := func(o probeOutcome) accessState {
		if !o.ran || !o.known {
			return stateUnknown
		}
		if o.allowed {
			return stateAllowed
		}
		return stateDenied
	}
	for c, o := range map[capability]probeOutcome{capDownload: msg.download, capShare: msg.download, capUpload: msg.upload, capNewFolder: msg.upload} {
		s.Record(msg.bucket, msg.prefix, c, state(o), sourceProbe, "")
	}
	del := state(msg.delete)
	if download, _, _ := s.State(msg.bucket, msg.prefix, capDownload); del == stateDenied && download == stateDenied {
		return
	}
	s.Record(msg.bucket, msg.prefix, capDelete, del, sourceProbe, "")
}

// probeFolder returns the probes for a folder that just listed successfully,
// at most once per folder per session (r forgets the folder first).
// Capabilities settled by the s3m policy are not probed. Download needs a
// listed file. Upload is probed only when Download is known allowed, from the
// record or from the Download probe just sent: its If-Match request needs
// read permission, so a write-only key would be denied falsely. Otherwise
// Upload stays unknown and is learned on first use. Only a Download result
// for this exact folder counts.
func (m bucketsModel) probeFolder(bucket bucketItem, prefix string, items []awsClient.BrowseItem) tea.Cmd {
	if m.client == nil || m.client.S3 == nil || !m.access.needsProbe(bucket.name, prefix) {
		return nil
	}
	m.access.markProbed(bucket.name, prefix)
	file := ""
	for _, item := range items {
		if !item.IsFolder && item.Key != "" {
			file = item.Key
			break
		}
	}
	byPolicy := func(c capability) bool {
		_, source, _ := m.access.State(bucket.name, prefix, c)
		return source == sourcePolicy
	}
	// Only a Download result for this exact folder counts: a bucket-level
	// result could hide a prefix-scoped denial and cause a false Upload denial.
	downloadKnown := m.access.Exact(bucket.name, prefix, capDownload).state
	runDownload := file != "" && !byPolicy(capDownload)
	runUpload := !byPolicy(capUpload) && (runDownload || downloadKnown == stateAllowed)
	runDelete := !byPolicy(capDelete)
	if !runDownload && !runUpload && !runDelete {
		return nil
	}
	client := m.client
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		result := probeResultMsg{bucket: bucket.name, prefix: prefix}
		downloadAllowed := downloadKnown == stateAllowed
		if runDownload {
			allowed, known, _ := client.ProbeDownload(ctx, bucket.name, file, bucket.region)
			result.download = probeOutcome{ran: true, allowed: allowed, known: known}
			downloadAllowed = known && allowed
		}
		if runUpload && downloadAllowed {
			allowed, known, _ := client.ProbeUpload(ctx, bucket.name, prefix, bucket.region)
			result.upload = probeOutcome{ran: true, allowed: allowed, known: known}
		}
		if runDelete {
			allowed, known, _ := client.ProbeDelete(ctx, bucket.name, prefix, bucket.region)
			result.delete = probeOutcome{ran: true, allowed: allowed, known: known}
		}
		return result
	}
}

// currentItem is the bucket under the cursor, or a zero item.
func (m bucketsModel) currentItem() bucketItem {
	if m.cursor < 0 || m.cursor >= len(m.items) {
		return bucketItem{}
	}
	return m.items[m.cursor]
}

// openScope is the bucket and folder whose access the header summarises:
// the open bucket, or the account on the bucket list.
func (m bucketsModel) openScope() (bucket, prefix string) {
	switch m.mode {
	case bucketsList, bucketsCreate, bucketsTypeDelete, bucketsConfirmDelete, bucketsConfirmDeleteNonEmpty, bucketsOpenByName:
		return "", ""
	}
	return m.currentBucketName(), m.browsePrefix
}

// Bucket list sources when s3:ListAllMyBuckets is denied.
const (
	noteFromPolicy = "From your s3m access policy"
	noteFromRecent = "Buckets you've opened with this profile"
	noteFromBoth   = "From your s3m access policy and buckets you've opened"
	noteNoSource   = "This key can't list buckets. Press o to open one by name."
)

// setOwnBuckets keeps the own-policy buckets for the fallback list.
func (m *bucketsModel) setOwnBuckets(accesses []model.BucketAccess) tea.Cmd {
	m.ownBuckets = append([]model.BucketAccess(nil), accesses...)
	return m.refreshFallbackList()
}

// refreshFallbackList rebuilds the bucket list from the own policy and the
// remembered buckets while ListBuckets is denied. It waits while a bucket is
// open, so the cursor keeps pointing at it; leaving the bucket rebuilds.
func (m *bucketsModel) refreshFallbackList() tea.Cmd {
	if !m.listDenied {
		return nil
	}
	if bucket, _ := m.openScope(); bucket != "" {
		return nil
	}
	focused := m.currentBucketName()
	var items []bucketItem
	seen := map[string]int{}
	add := func(item bucketItem) {
		if i, ok := seen[item.name]; ok {
			if items[i].region == "" {
				items[i].region = item.region
			}
			return
		}
		if item.region == "" {
			item.region = m.knownRegions[item.name]
		}
		seen[item.name] = len(items)
		items = append(items, item)
	}
	for _, a := range m.ownBuckets {
		add(bucketItem{name: a.Bucket, level: levelLabel(a.Permission)})
	}
	policyCount := len(items)
	for _, r := range m.recent {
		add(bucketItem{name: r.Name, region: r.Region})
	}
	fromPolicy, fromRecent := policyCount > 0, len(items) > policyCount
	switch {
	case fromPolicy && fromRecent:
		m.listNote = noteFromBoth
	case fromPolicy:
		m.listNote = noteFromPolicy
	case fromRecent:
		m.listNote = noteFromRecent
	default:
		m.listNote = noteNoSource
	}
	m.fullBuckets = append([]bucketItem{}, items...)
	m.items = items
	if m.filterScope == "buckets" {
		m.applyFilter()
	}
	m.cursor = 0
	for i, item := range m.items {
		if item.name == focused {
			m.cursor = i
		}
	}
	return m.resolveRegions()
}

// resolveRegions looks up missing regions with GetBucketRegion (HeadBucket),
// once per bucket.
func (m *bucketsModel) resolveRegions() tea.Cmd {
	if m.client == nil || m.client.S3 == nil {
		return nil
	}
	if m.regionRequested == nil {
		m.regionRequested = map[string]bool{}
	}
	var cmds []tea.Cmd
	for _, item := range m.fullBuckets {
		if item.region != "" || m.regionRequested[item.name] {
			continue
		}
		m.regionRequested[item.name] = true
		name, client := item.name, m.client
		cmds = append(cmds, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			region, err := client.GetBucketRegion(ctx, name)
			if err != nil {
				return nil
			}
			return bucketRegionMsg{name: name, region: region}
		})
	}
	return tea.Batch(cmds...)
}

// setRegion fills a resolved region into the list.
func (m *bucketsModel) setRegion(name, region string) {
	if m.knownRegions == nil {
		m.knownRegions = map[string]string{}
	}
	m.knownRegions[name] = region
	for _, list := range [][]bucketItem{m.items, m.fullBuckets} {
		for i := range list {
			if list[i].name == name && list[i].region == "" {
				list[i].region = region
			}
		}
	}
}

// rememberOpened records a bucket that listed successfully, unless it is
// already the most recent entry with the same region.
func (m *bucketsModel) rememberOpened(bucket bucketItem) tea.Cmd {
	if m.client == nil || m.client.Account == "" {
		return nil
	}
	if len(m.recent) > 0 && m.recent[0].Name == bucket.name && m.recent[0].Region == bucket.region {
		return nil
	}
	m.recent = pushRecent(m.recent, recentBucket{Name: bucket.name, Region: bucket.region})
	account, profile := m.client.Account, m.client.Profile
	return func() tea.Msg {
		_ = rememberRecent(account, profile, bucket.name, bucket.region)
		return nil
	}
}

// forgetIfGone drops a remembered bucket whose opening listing was denied or
// found no bucket.
func (m *bucketsModel) forgetIfGone(bucket, prefix string, err error) tea.Cmd {
	if m.client == nil || m.client.Account == "" || bucket == "" || prefix != "" {
		return nil
	}
	f := awsClient.Explain(err)
	if f == nil || f.Kind != awsClient.KindDenied && f.Code != "NoSuchBucket" {
		return nil
	}
	m.recent = dropRecent(m.recent, bucket)
	account, profile := m.client.Account, m.client.Profile
	return func() tea.Msg {
		_ = forgetRecent(account, profile, bucket)
		return nil
	}
}

// updateOpenByName handles the "Open bucket by name" dialog.
func (m bucketsModel) updateOpenByName(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.mode = bucketsList
		m.openResolving = false
		m.clearError("open")
		return m, nil
	case "enter":
		if m.openResolving {
			return m, nil
		}
		name := m.openInput.Value()
		if err := validateBucketName(name); err != nil {
			m.setError("open", err)
			return m, nil
		}
		m.clearError("open")
		m.openResolving = true
		client := m.client
		return m, func() tea.Msg {
			region := ""
			if client != nil && client.S3 != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				region, _ = client.GetBucketRegion(ctx, name)
			}
			if region == "" && client != nil {
				region = client.Region
			}
			return bucketOpenResolvedMsg{name: name, region: region}
		}
	}
	var cmd tea.Cmd
	m.openInput, cmd = m.openInput.Update(msg)
	return m, cmd
}

// openResolved adds a bucket opened by name to the list and opens it.
func (m bucketsModel) openResolved(msg bucketOpenResolvedMsg) (bucketsModel, tea.Cmd) {
	if m.mode != bucketsOpenByName || !m.openResolving {
		return m, nil
	}
	m.openResolving = false
	m.mode = bucketsList
	m.clearFilter()
	m.setRegion(msg.name, msg.region)
	index := -1
	for i, item := range m.items {
		if item.name == msg.name {
			index = i
			if m.items[i].region == "" {
				m.items[i].region = msg.region
			}
		}
	}
	if index < 0 {
		item := bucketItem{name: msg.name, region: msg.region}
		m.items = append(m.items, item)
		m.fullBuckets = append(append([]bucketItem{}, m.fullBuckets...), item)
		index = len(m.items) - 1
	}
	m.cursor = index
	return m.openSelectedBucket()
}
