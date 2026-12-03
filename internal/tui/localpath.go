package tui

import (
	"os"
	"path/filepath"
	"strings"
)

// expandHome replaces a leading "~", "~/" or "~\" with the home directory.
// Other paths, including "~name", are returned unchanged, as is everything
// when the home directory is unknown.
func expandHome(p string) string {
	if p != "~" && !strings.HasPrefix(p, "~/") && !strings.HasPrefix(p, `~\`) {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	if p == "~" {
		return home
	}
	return filepath.Join(home, p[2:])
}
