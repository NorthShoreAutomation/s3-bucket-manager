package tui

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/dcorbell/s3m/internal/buildinfo"
)

// TestMain keeps every test away from the real config dir: the recent-bucket
// store writes under $XDG_CONFIG_HOME. It also pins the local time zone and
// the version so the rendered frames, and so the golden files, match on
// every machine and build.
// appMissingHint is the production missingHint, saved before TestMain
// replaces it.
var appMissingHint func(screenID, rowKind, string)

func TestMain(m *testing.M) {
	time.Local = time.UTC
	// The top bar shows the version; a build with -ldflags must not move
	// the golden files.
	buildinfo.Version = "dev"
	// Progress ticks fire at once, so transfer tests do not wait 250ms.
	progressTickInterval = 0
	// A press with no hinted action is a bug every view test catches. The
	// app's own default is kept for the test that checks it.
	appMissingHint = missingHint
	missingHint = func(s screenID, row rowKind, press string) {
		panic(fmt.Sprintf("no hint for %q on screen %d, row kind %d", press, s, row))
	}
	dir, err := os.MkdirTemp("", "s3m-tui-config-")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("XDG_CONFIG_HOME", dir); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
