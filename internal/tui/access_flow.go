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
	case listCheckMsg:
		s.setChecking(msg.bucket, "", false, capListFiles)
		s.Record(msg.bucket, "", capListFiles, msg.outcome.state(), sourceProbe, "")
	case bucketsLoadedMsg:
		s.ObserveSuccess("", "", capListBuckets)
	case browseLoadedMsg:
		// The folder listing is the List files probe.
		s.claim(or(msg.bucket, bucket), msg.prefix, capListFiles)
		s.setChecking(or(msg.bucket, bucket), msg.prefix, false, capListFiles)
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
		case "delete", "permission", "refresh":
			s.ObserveSuccess("", "", capManageUsers)
		case "new-key", "key-change":
			s.ObserveSuccess("", "", capManageKeys)
		case "buckets":
			s.ObserveSuccess("", "", capListBuckets)
		}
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
	items, note := m.fallbackBuckets()
	m.listNote = note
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
	return tea.Batch(m.resolveRegions(), m.checkBucketList())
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
