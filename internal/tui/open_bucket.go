package tui

import (
	"context"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// bucketOpenResolvedMsg carries the region found for a bucket typed in the
// open-by-name dialog.
type bucketOpenResolvedMsg struct {
	name, region string
	request      uint64
}

// normalizeBucketName accepts "name", "s3://name" or "s3://name/path".
func normalizeBucketName(input string) string {
	name := strings.TrimSpace(input)
	name = strings.TrimPrefix(name, "s3://")
	if slash := strings.Index(name, "/"); slash >= 0 {
		name = name[:slash]
	}
	return name
}

// beginOpenByName opens the o dialog.
func (m bucketsModel) beginOpenByName() (bucketsModel, tea.Cmd) {
	m.errs.clear(errOpen)
	m.mode = bucketsOpenByName
	m.openResolving = false
	m.openInput.SetValue("")
	m.openInput.Focus()
	return m, textinput.Blink
}

// updateOpenByName handles keys in the o dialog. Enter opens a listed
// bucket directly; otherwise it resolves the bucket's region in the
// background, then opens the bucket. The bucket is remembered once
// its first listing succeeds and forgotten if that listing is denied or
// finds no bucket (see rememberOpened and forgetIfGone).
func (m bucketsModel) updateOpenByName(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	if m.openResolving {
		if msg.String() == "esc" {
			m.openResolving = false
			m.openLoad.next() // the resolved region is dropped
			m.mode = bucketsList
			m.openInput.Blur()
		}
		return m, nil
	}
	if handled, discard := m.discard.key(msg.String(), strings.TrimSpace(m.openInput.Value()) != ""); handled {
		if !discard {
			return m, nil
		}
		msg = tea.KeyMsg{Type: tea.KeyEsc}
	}
	switch msg.String() {
	case "esc":
		m.mode = bucketsList
		m.openInput.Blur()
		m.errs.clear(errOpen)
		return m, nil
	case "enter":
		name := normalizeBucketName(m.openInput.Value())
		if name == "" {
			return m, nil
		}
		if err := awsClient.ValidateBucketName(name); err != nil {
			m.errs.set(errOpen, plainError(err.Error())) // a message, no details
			return m, nil
		}
		m.errs.clear(errOpen)
		m.clearFilter()
		for _, item := range m.items {
			if item.name == name && item.region != "" {
				m.openInput.Blur()
				m.mode = bucketsList
				return m.openBucketNamed(name)
			}
		}
		m.openResolving = true
		request, client := m.openLoad.next(), m.client
		return m, tea.Batch(m.spinner.Tick, func() tea.Msg {
			region := ""
			if client != nil {
				if client.S3 != nil {
					ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
					defer cancel()
					if resolved, err := client.GetBucketRegion(ctx, name); err == nil {
						region = resolved
					}
				}
				if region == "" {
					region = client.Region
				}
			}
			return bucketOpenResolvedMsg{name: name, region: region, request: request}
		})
	}
	var cmd tea.Cmd
	m.openInput, cmd = m.openInput.Update(msg)
	return m, cmd
}

// openResolved adds the typed bucket to the list, unless it is already
// listed, and opens it.
func (m bucketsModel) openResolved(msg bucketOpenResolvedMsg) (bucketsModel, tea.Cmd) {
	if m.mode != bucketsOpenByName || !m.openResolving || !m.openLoad.current(msg.request) {
		return m, nil
	}
	m.openResolving = false
	m.openInput.Blur()
	m.mode = bucketsList
	m.clearFilter()
	m.setRegion(msg.name, msg.region)
	listed := false
	for i := range m.items {
		if m.items[i].name == msg.name {
			listed = true
			if m.items[i].region == "" {
				m.items[i].region = msg.region
			}
		}
	}
	if !listed {
		item := bucketItem{name: msg.name, region: msg.region}
		if level, ok := m.access.policyLevel(msg.name); ok {
			item.access = levelLabel(level)
		}
		m.items = append(m.items, item)
		m.fullBuckets = append(append([]bucketItem{}, m.fullBuckets...), item)
	}
	return m.openBucketNamed(msg.name)
}
