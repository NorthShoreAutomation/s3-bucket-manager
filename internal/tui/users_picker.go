package tui

import (
	"context"
	"fmt"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/dcorbell/s3m/internal/model"
)

// bucketPicker is a filtered list of buckets to grant a user, in the New
// user wizard and in Add bucket access. Its load error is usersModel's
// errUserPicker.
type bucketPicker struct {
	listState
	items   []bucketItem
	filter  userFilter
	loading bool
	load    latest
	// user is whom the buckets are for; a result for anyone else is
	// dropped. It is "" in the New user wizard.
	user string
}

// start loads the buckets for user, from the first row and unfiltered.
func (p *bucketPicker) start(m usersModel, user string) tea.Cmd {
	p.loading = true
	p.listState = listState{}
	p.filter = userFilter{}
	p.user = user
	id, client := p.load.next(), m.client
	return func() tea.Msg {
		buckets, err := client.ListBuckets(context.Background())
		items := make([]bucketItem, len(buckets))
		for i, b := range buckets {
			items[i] = bucketItem{name: b.Name, region: b.Region}
		}
		return usersResultMsg{id: id, kind: resultBuckets, username: user, buckets: items, err: err}
	}
}

// accepts reports whether r is the result of the picker's newest load.
func (p bucketPicker) accepts(r usersResultMsg) bool {
	return p.load.current(r.id) && r.username == p.user
}

// apply shows a bucket list result, leaving out the buckets the user has
// already, and keeps chosen focused when it is still listed.
func (p *bucketPicker) apply(r usersResultMsg, assigned []model.BucketAccess, chosen string) {
	p.loading = false
	p.items = nil
	if r.err != nil {
		return
	}
	has := map[string]bool{}
	for _, a := range assigned {
		has[a.Bucket] = true
	}
	for _, b := range r.buckets {
		if !has[b.name] {
			p.items = append(p.items, b)
		}
	}
	if chosen == "" {
		return
	}
	for i, idx := range p.indices() {
		if p.items[idx].name == chosen {
			p.cursor = i
		}
	}
}

// indices are the rows the filter shows, as indexes into items.
func (p bucketPicker) indices() []int {
	var out []int
	for i, b := range p.items {
		if p.filter.matches(b.name) {
			out = append(out, i)
		}
	}
	return out
}

// selected is the bucket on the cursor row, if any.
func (p bucketPicker) selected() (bucketItem, bool) {
	indices := p.indices()
	if len(indices) == 0 {
		return bucketItem{}, false
	}
	return p.items[indices[p.cursor]], true
}

// key applies a filter key, which it reports, or moves the cursor over
// rows visible rows.
func (p *bucketPicker) key(msg tea.KeyMsg, rows int) bool {
	if p.filter.key(msg) {
		p.listState = listState{}
		return true
	}
	p.move(msg.String(), len(p.indices()), rows)
	return false
}

// pickerHead is the lines above the bucket list in a bucket picker popup:
// who it is for, err and the picker's own error, and the filter.
func (m usersModel) pickerHead(p bucketPicker, who string, err error, inner int) []string {
	head := []string{dimStyle.Render(middleTruncate(who, inner))}
	head = append(head, errorLines(err, "", inner, m.detailsKey())...)
	head = append(head, errorLines(m.errs.get(errUserPicker), "", inner, m.detailsKey())...)
	return append(head, p.filter.view(len(p.indices()), len(p.items)))
}

// pickerRows is how many buckets show in a bucket picker popup.
func (m usersModel) pickerRows(p bucketPicker, who string, err error) int {
	width, height := m.size()
	return max(1, bodyRows(popupMedium, width, height, false)-len(m.pickerHead(p, who, err, popupInner(popupMedium, width)))-1)
}

// pickerLoading reports whether p, or the access it adds to, is loading.
func (m usersModel) pickerLoading(p bucketPicker) bool { return p.loading || m.detail.loading }

// pickerLines is a bucket picker popup's body: the head, then the buckets
// around the cursor and where the list is.
func (m usersModel) pickerLines(p bucketPicker, who string, err error) []string {
	width, _ := m.size()
	inner := popupInner(popupMedium, width)
	lines := m.pickerHead(p, who, err, inner)
	if m.pickerLoading(p) {
		return append(lines, "Loading buckets...")
	}
	indices := p.indices()
	switch {
	case len(indices) == 0 && m.errs.get(errUserPicker) != nil && len(p.items) == 0:
		return append(lines, viewBucketsUnavailable(m.errs.get(errUserPicker)))
	case len(indices) == 0:
		return append(lines, "No matching buckets. Clear the filter or create a bucket.")
	}
	nameWidth := max(10, inner-2-2-14)
	start, end := p.window(len(indices), m.pickerRows(p, who, err))
	for row := start; row < end; row++ {
		b := p.items[indices[row]]
		line := pad(middleTruncate(b.label(), nameWidth), nameWidth) + "  " + clean(b.region)
		if row == p.cursor {
			lines = append(lines, cursorRow(line, inner))
			continue
		}
		lines = append(lines, "  "+line)
	}
	return append(lines, dimStyle.Render(fmt.Sprintf("Showing %d-%d of %d", start+1, end, len(indices))))
}

// pickerHints are a bucket picker's keys.
func (m usersModel) pickerHints(p bucketPicker) []keyHint {
	if hints := filterHints(p.filter.active); hints != nil {
		return hints
	}
	if m.pickerLoading(p) {
		return []keyHint{{"r", "retry"}, {"Esc", "back"}}
	}
	return []keyHint{{"Enter", "select"}, {"/", "filter"}, {"r", "refresh"}, {"Esc", "back"}}
}
