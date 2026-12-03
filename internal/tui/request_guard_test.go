package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/model"
)

// usersInFlight is a users model waiting on one request of every kind, all
// numbered current, for alice.
func usersInFlight(mode usersMode) usersModel {
	m := newUsersModel(&awsClient.Client{IAM: &fakeIAM{}})
	m.width, m.height = 100, 30
	m.detail.user = "alice"
	m.list.items = []userItem{{name: "alice"}}
	m.detail.items = []model.BucketAccess{{Bucket: "old-bucket", Permission: model.PermRead}}
	setUsersMode(&m, mode)
	m.list.load, m.detail.load, m.mutation.id, m.keys.load = current, current, current, current
	setPickerRequest(&m, current)
	m.list.loading, m.detail.loading, m.keys.loading, m.mutation.running = true, true, true, true
	return m
}

// current is the request number usersInFlight waits on; stale is older.
const current, stale = 5, 4

// usersState is what a result may change; a dropped result changes none
// of it.
func usersState(m usersModel) string {
	return fmt.Sprintf("mode=%d loading=%v/%v/%v/%v mutating=%v items=%v access=%v buckets=%v keys=%v picker=%v msg=%q detail=%q creds=%v",
		usersModeOf(m), m.list.loading, m.detail.loading, m.keys.loading, pickerLoading(m), m.mutation.running, m.list.items, m.detail.items, pickerBuckets(m), m.keys.items,
		m.errs.get(errUserPicker), m.message, m.detailMessage, m.creds.username)
}

// A result for an older request, or for another user than the one on
// screen, is dropped whole; the current one is applied. The guards are what
// keep a slow read from overwriting a newer one.
func TestUsersResultsFromOldRequestsOrOtherUsersAreDropped(t *testing.T) {
	failed := errors.New("boom")
	for _, c := range []struct {
		kind    usersResult
		mode    usersMode
		msg     usersResultMsg // id and username are filled in per case
		perUser bool           // the guard also checks the username
		applies func(m usersModel) bool
	}{
		{resultList, usersList, usersResultMsg{items: []userItem{{name: "new"}}}, false,
			func(m usersModel) bool { return !m.list.loading && m.list.items[0].name == "new" }},
		{resultAccess, usersDetail, usersResultMsg{access: []model.BucketAccess{{Bucket: "new-bucket", Permission: model.PermRead}}}, true,
			func(m usersModel) bool { return !m.detail.loading && m.detail.items[0].Bucket == "new-bucket" }},
		{resultBuckets, usersDetailPickBucket, usersResultMsg{buckets: []bucketItem{{name: "new-bucket"}}}, true,
			func(m usersModel) bool { return len(pickerBuckets(m)) == 1 }},
		{resultPermission, usersDetailReview, usersResultMsg{access: []model.BucketAccess{{Bucket: "new-bucket", Permission: model.PermRead}}, message: "changed"}, true,
			func(m usersModel) bool { return !m.mutation.running && m.detailMessage == "changed" }},
		{resultCreate, usersCreateReview, usersResultMsg{err: failed}, false,
			func(m usersModel) bool { return !m.mutation.running && m.messageErr() == failed }},
		{resultNewKey, usersKeyReview, usersResultMsg{key: &model.AccessKey{AccessKeyID: "EXAMPLEKEYID0001", SecretAccessKey: "sample"}}, false,
			func(m usersModel) bool { return usersModeOf(m) == usersShowCreds }},
		{resultKeys, usersKeys, usersResultMsg{keys: []model.AccessKey{{AccessKeyID: "EXAMPLEKEYID0001"}}}, true,
			func(m usersModel) bool { return !m.keys.loading && len(m.keys.items) == 1 }},
		{resultKeyChange, usersKeyReview, usersResultMsg{message: "deactivated"}, true,
			func(m usersModel) bool { return !m.mutation.running && m.detailMessage == "deactivated" }},
		{resultRefresh, usersRefreshPolicies, usersResultMsg{message: "refreshed"}, false,
			func(m usersModel) bool { return !m.mutation.running && m.message == "refreshed" }},
		{resultDelete, usersConfirmDelete, usersResultMsg{message: "deleted"}, false,
			func(m usersModel) bool { return !m.mutation.running && m.message == "deleted" }},
	} {
		t.Run(string(c.kind), func(t *testing.T) {
			send := func(id uint64, user string) (usersModel, usersModel) {
				before := usersInFlight(c.mode)
				msg := c.msg
				msg.kind, msg.id, msg.username = c.kind, id, user
				after, _ := before.update(msg)
				return before, after
			}
			before, after := send(stale, "alice")
			if usersState(after) != usersState(before) {
				t.Errorf("a stale %s result was applied:\nbefore %s\nafter  %s", c.kind, usersState(before), usersState(after))
			}
			if c.perUser {
				before, after = send(current, "bob")
				if usersState(after) != usersState(before) {
					t.Errorf("a %s result for another user was applied:\nbefore %s\nafter  %s", c.kind, usersState(before), usersState(after))
				}
			}
			if _, after = send(current, "alice"); !c.applies(after) {
				t.Errorf("the current %s result was not applied: %s", c.kind, usersState(after))
			}
		})
	}
}

// Esc or ctrl+c while a bucket change is in flight cancels its context and
// says it is waiting; the change stays pending until its result arrives,
// and other keys do nothing.
func TestBucketMutationCancellationWaitsForResult(t *testing.T) {
	for _, k := range []string{"esc", "ctrl+c"} {
		t.Run(k, func(t *testing.T) {
			m := filesModel("a.txt")
			m.width, m.height = 100, 30
			cancels := 0
			m.mutation = task{running: true, id: 3}
			m.mutation.cancel = func() { cancels++ }

			for _, other := range []string{"x", "enter", "q", "d"} {
				next, cmd := m.update(key(other))
				if cmd != nil || cancels != 0 || next.cancelling() || next.mode != bucketDetail || !next.mutation.running {
					t.Fatalf("%s while a change is pending: cmd %v, cancels %d, cancelling %v, mode %v", other, cmd != nil, cancels, next.cancelling(), next.mode)
				}
			}
			m, cmd := m.update(key(k))
			if cmd != nil || cancels != 1 || !m.cancelling() || !m.mutation.running || m.mode != bucketDetail {
				t.Fatalf("%s: cmd %v, cancels %d, cancelling %v, pending %v", k, cmd != nil, cancels, m.cancelling(), m.mutation.running)
			}
			if view := ansi.Strip(m.view()); !strings.Contains(view, "Cancelling. Waiting for completion...") {
				t.Fatalf("no waiting notice:\n%s", view)
			}
			// The result, cancelled, ends the wait.
			m, _ = m.update(bucketErrorMsg{err: context.Canceled, task: 3})
			if m.cancelling() || m.mutation.running || m.mutation.cancel != nil {
				t.Fatalf("still waiting after the result: cancelling %v, pending %v", m.cancelling(), m.mutation.running)
			}
		})
	}
}
