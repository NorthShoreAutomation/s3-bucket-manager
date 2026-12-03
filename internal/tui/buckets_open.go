package tui

import (
	"context"
	"errors"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// Detail view tabs.
const (
	tabFiles   = 0
	tabAccess  = 1
	tabDetails = 2
)

// openBucket is the bucket the detail view shows and what is loaded for
// it. It is its own value, so the bucket list can change under it.
type openBucket struct {
	bucket       bucketItem
	tab          int              // tabFiles, tabAccess or tabDetails
	prefixes     []prefixItem     // the folders the Access tab lists
	policyNote   string           // why the bucket policy state is unknown; empty when known or not loaded
	users        []bucketUserItem // the managed users with access
	usersLoading bool
	// accessCursor is the Access row under the cursor, in display order:
	// 0 is the bucket, then the folders, then the users.
	accessCursor int
	// The latest read of each kind; a zero value drops every result, so
	// results still on their way for a bucket that was left never land.
	prefixLoad, usersLoad, metadataLoad latest
}

// inBucket reports whether the detail view or one of its dialogs shows.
func (m bucketsModel) inBucket() bool {
	switch m.mode {
	case bucketsList, bucketsCreate, bucketsConfirmDeleteNonEmpty, bucketsOpenByName:
		return false
	}
	return true
}

// currentItem is the open bucket, or on the list the bucket under the
// cursor, or a zero item.
func (m bucketsModel) currentItem() bucketItem {
	if m.inBucket() {
		return m.open.bucket
	}
	return m.cursorItem()
}

// currentBucketName is currentItem's name.
func (m bucketsModel) currentBucketName() string { return m.currentItem().name }

// cursorItem is the listed bucket under the cursor, or a zero item.
func (m bucketsModel) cursorItem() bucketItem {
	if m.list.cursor < 0 || m.list.cursor >= len(m.items) {
		return bucketItem{}
	}
	return m.items[m.list.cursor]
}

// focusListed moves the list cursor to the bucket called name, if listed.
func (m *bucketsModel) focusListed(name string) bool {
	for i, item := range m.items {
		if item.name == name {
			m.list.cursor = i
			return true
		}
	}
	return false
}

// openBucketNamed opens the named bucket from the list on its Files tab.
func (m bucketsModel) openBucketNamed(name string) (bucketsModel, tea.Cmd) {
	m.clearFilter()
	if !m.focusListed(name) {
		return m, nil
	}
	m.mode = bucketDetail
	// A fresh openBucket: what was loaded for the last one is dropped.
	m.open = openBucket{bucket: m.items[m.list.cursor], usersLoading: true}
	m.open.bucket.policyKnown = false
	m.files = fileBrowser{}
	m.setDetailMessage("")
	m.popup = nil
	m.errs.clear(bucketErrorKinds...)
	m.loading = true
	cmd := tea.Batch(m.spinner.Tick, m.loadBrowse(), m.loadPrefixes(), m.loadBucketUsers(), m.loadDirectBucketMetadata())
	return m, cmd
}

// leaveBucket returns to the bucket list, or quits with --bucket.
func (m bucketsModel) leaveBucket() (bucketsModel, tea.Cmd) {
	m.clearFilter()
	m.mode = bucketsList
	// The list keeps what was learnt about the bucket, as its row.
	left := m.open.bucket
	if !m.focusListed(left.name) && left.name != "" {
		m.items = append(m.items, left)
		m.fullBuckets = append(append([]bucketItem{}, m.fullBuckets...), left)
		m.list.cursor = len(m.items) - 1
	}
	if left.name != "" {
		m.items[m.list.cursor] = left
		// The unfiltered list too, so clearing a filter keeps the row.
		m.fullBuckets = append([]bucketItem{}, m.fullBuckets...)
		for i := range m.fullBuckets {
			if m.fullBuckets[i].name == left.name {
				m.fullBuckets[i] = left
			}
		}
	}
	// Zero values drop the results still on their way for the bucket left.
	m.open = openBucket{}
	m.files = fileBrowser{}
	m.setDetailMessage("")
	m.errs.clear(bucketErrorKinds...)
	if m.directBucket {
		return m, tea.Quit
	}
	cmd := m.refreshFallbackList()
	// The list may now show rows no check has reached yet.
	return m, tea.Batch(cmd, m.checkBucketList())
}

// loadPrefixes fetches prefix list and access status for the currently selected bucket.
func (m *bucketsModel) loadPrefixes() tea.Cmd {
	bucket := m.open.bucket
	request, client := m.open.prefixLoad.next(), m.client
	return func() tea.Msg {
		ctx := context.Background()
		prefixNames, err := client.ListPrefixes(ctx, bucket.name, bucket.region)
		if err != nil {
			return bucketErrorMsg{err: err, kind: errPrefixes, bucket: bucket.name, request: request}
		}
		accesses, err := client.GetPrefixAccessStatus(ctx, bucket.name, bucket.region, append([]string{""}, prefixNames...))
		var policyErr error
		if errors.Is(err, awsClient.ErrPolicyUnreadable) {
			// Keep the listing; public state is shown as unknown.
			policyErr, err = err, nil
		}
		if err != nil {
			return bucketErrorMsg{err: err, kind: errPrefixes, bucket: bucket.name, request: request}
		}
		items := make([]prefixItem, 0, len(prefixNames))
		var root prefixItem
		for _, a := range accesses {
			if a.Prefix == "" {
				root = prefixItemFor(a)
				continue
			}
			items = append(items, prefixItemFor(a))
		}
		return prefixesLoadedMsg{bucket: bucket.name, prefixes: items, request: request, rootPublic: root.isPublic, rootCustomised: root.customised, known: policyErr == nil, policyErr: policyErr}
	}
}

func (m *bucketsModel) loadDirectBucketMetadata() tea.Cmd {
	bucket := m.open.bucket
	request, client, direct := m.open.metadataLoad.next(), m.client, m.directBucket
	return func() tea.Msg {
		ctx := context.Background()
		item := bucket
		msg := directBucketMetadataLoadedMsg{request: request}

		if direct && item.created == "" {
			buckets, err := client.ListBuckets(ctx)
			msg.listErr = err
			for _, b := range buckets {
				if b.Name != bucket.name {
					continue
				}
				item.region = b.Region
				item.created = b.CreationDate.Format("2006-01-02")
				break
			}
		}

		stats, statsErr := client.GetBucketStats(ctx, bucket.name, item.region)
		msg.statsErr = statsErr
		item.objects = stats.ObjectCount
		item.sizeBytes = stats.SizeBytes
		item.statsKnown = statsErr == nil && stats.Known
		item.statsUpdated = stats.UpdatedAt
		item.statsChecked = true
		item.statsErr = statsErr

		item.isPublic, item.accessKnown, msg.publicErr = client.PublicAccessStatus(ctx, bucket.name, item.region)

		msg.bucket = item
		return msg
	}
}

// loadBucketUsers fetches the list of users with access to the currently selected bucket.
func (m *bucketsModel) loadBucketUsers() tea.Cmd {
	bucket := m.open.bucket
	request, client := m.open.usersLoad.next(), m.client
	return func() tea.Msg {
		ctx := context.Background()
		users, err := client.ListBucketUsers(ctx, bucket.name)
		if err != nil {
			return bucketUsersLoadedMsg{bucket: bucket.name, err: err, request: request}
		}
		return bucketUsersLoadedMsg{bucket: bucket.name, users: users, request: request}
	}
}

// openScope is the bucket and folder whose access the header summarises:
// the open bucket, or the account on the bucket list.
func (m bucketsModel) openScope() (bucket, prefix string) {
	if !m.inBucket() {
		return "", ""
	}
	return m.open.bucket.name, m.files.prefix
}

// reloadBucketUsers reloads the users with access to the open bucket,
// while its detail view shows.
func (m *bucketsModel) reloadBucketUsers() tea.Cmd {
	if m.mode != bucketDetail || m.open.bucket.name == "" {
		return nil
	}
	m.open.usersLoading = true
	return m.loadBucketUsers()
}

// openDirect opens bucket, in region, as the only bucket: the --bucket
// start, for credentials that may not list buckets. It returns the loads.
func (m *bucketsModel) openDirect(bucket, region string) tea.Cmd {
	m.items = []bucketItem{{name: bucket, region: region}}
	m.list.cursor = 0
	m.mode = bucketDetail
	m.open = openBucket{bucket: m.items[0], usersLoading: true}
	m.loading = true
	m.directBucket = true
	return tea.Batch(
		m.spinner.Tick,
		m.loadDirectBucketMetadata(),
		m.loadBrowse(),
		m.loadPrefixes(),
		m.loadBucketUsers(),
	)
}

// resize sets the size of the area under the top bar.
func (m *bucketsModel) resize(width, height int) {
	m.width, m.height = width, height
	m.fitPathField()
}

// checkShownList checks the rows of the bucket list a resize brought into
// view, when the list is the screen.
func (m bucketsModel) checkShownList() tea.Cmd {
	if m.mode != bucketsList {
		return nil
	}
	return m.checkBucketList()
}

// setStatus shows text on the current screen's status line.
func (m *bucketsModel) setStatus(text string) {
	if m.mode == bucketsList {
		m.message = text
		return
	}
	m.setDetailMessage(text)
}

// resultScope is the bucket and folder a result without its own belongs
// to: the bucket open or under the cursor, and the browsed folder.
func (m bucketsModel) resultScope() (bucket, prefix string) {
	return m.currentBucketName(), m.files.prefix
}

// listingDenied reports whether ListBuckets was denied, which still proves
// the credentials work.
func (m bucketsModel) listingDenied() bool { return m.listDenied }

// failures are the errors the bucket screens hold, by kind.
func (m bucketsModel) failures() errorSet { return m.errs }

// clearError drops the error of kind.
func (m *bucketsModel) clearError(kind errKind) { m.errs.clear(kind) }

// stopChecks cancels the checks still waiting, for a profile switch.
func (m bucketsModel) stopChecks() { m.checks.stop() }

// accountSummary describes the key outside a bucket: how many buckets it
// can see (from the list, or the fallback list while listing is denied)
// and whether it may manage IAM users ("admin"). Empty until the list
// loads.
func (m bucketsModel) accountSummary(access *sessionAccess) accessSummary {
	if m.listDenied && len(m.fullBucketsOrItems()) == 0 {
		return accessSummary{label: "can't list buckets", tone: toneWarn}
	}
	if m.loading && len(m.fullBucketsOrItems()) == 0 {
		return accessSummary{}
	}
	parts := []string{plural(len(m.fullBucketsOrItems()), "bucket")}
	switch access.lookup("", "", capManageUsers).state {
	case stateAllowed:
		parts = append(parts, "admin")
	case stateDenied:
		parts = append(parts, "no admin")
	}
	return accessSummary{label: strings.Join(parts, " · "), tone: toneDim}
}

// screenID is the screen whose Commands panel opens, or screenNone while a
// popup, a dialog or a long task is in front.
func (m bucketsModel) screenID() screenID {
	if m.popup != nil {
		return screenNone
	}
	switch m.mode {
	case bucketsList:
		return screenIDBuckets
	case bucketDetail:
		if m.transfer.active() || m.bulkDelete.running {
			return screenNone
		}
		switch m.open.tab {
		case tabAccess:
			return screenIDAccess
		case tabDetails:
			return screenIDDetails
		}
		return screenIDFiles
	}
	return screenNone
}
