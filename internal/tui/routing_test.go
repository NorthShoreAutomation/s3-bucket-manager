package tui

import (
	"testing"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
)

// Every message goes to the same model whichever screen shows, except
// keys, which go to the visible screen. Messages from outside s3m, such as
// spinner ticks, go to the bucket screens, which own every spinner.
func TestMessageRouting(t *testing.T) {
	buckets := []tea.Msg{
		recentLoadedMsg{}, bucketRegionMsg{}, bucketOpenResolvedMsg{}, folderFocusMsg{}, filterPauseMsg{},
		bucketDeleteCompleteMsg{}, bucketsLoadedMsg{}, bucketStatsMsg{}, deleteProgressMsg{}, prefixesLoadedMsg{},
		browseLoadedMsg{}, browseFolderCreatedMsg{}, folderCountedMsg{}, folderDeleteProgressMsg{}, selectionDeleteProgressMsg{},
		downloadDoneMsg{}, uploadDoneMsg{}, bucketUsersLoadedMsg{}, userPickerLoadedMsg{}, bucketAccessUpdatedMsg{},
		directBucketMetadataLoadedMsg{}, bucketErrorMsg{}, operationDoneMsg{}, urlUploadDoneMsg{}, urlUploadErrMsg{},
		urlUploadResolvedMsg{}, urlUploadResolveFailedMsg{}, sharePreparedMsg{}, shareGeneratedMsg{}, shareClosedMsg{},
		transferTickMsg{}, transferCheckedMsg{},
	}
	cases := []struct {
		msg  tea.Msg
		want target
	}{
		{key("j"), toScreen},
		{usersResultMsg{}, toUsers},
		{profilesLoadedMsg{}, toProfiles},
		{profileIdentityMsg{}, toProfiles},
		{profileSwitchedMsg{}, toProfiles},
		{ownAccessMsg{}, toApp},
		{probeResultMsg{}, toApp},
		{listCheckMsg{}, toApp},
		{spinner.TickMsg{}, toBuckets},
	}
	for _, msg := range buckets {
		cases = append(cases, struct {
			msg  tea.Msg
			want target
		}{msg, toBuckets})
	}
	for _, s := range []screen{screenBuckets, screenBucketDetail, screenUsers} {
		a := App{screen: s}
		for _, c := range cases {
			if got := a.route(c.msg); got != c.want {
				t.Errorf("screen %d: %T goes to %d, want %d", s, c.msg, got, c.want)
			}
		}
	}
}

// The bucket spinner keeps turning while the users screen shows, so it is
// still turning on the way back.
func TestBucketSpinnerTicksBehindTheUsersScreen(t *testing.T) {
	a := layoutApp(100, 30)
	usersListScene(&a)
	a.buckets.loading = true
	if cmd := step(&a, a.buckets.spinner.Tick()); cmd == nil {
		t.Fatal("the tick was dropped: the spinner stops")
	}
}
