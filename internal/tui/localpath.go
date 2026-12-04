package tui

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
)

// expandHome replaces a leading "~" or "~/", and on Windows "~\", with the
// home directory. On Unix "~\name" is a valid relative file name, so it is
// kept. Other paths, including "~name", are returned unchanged, as is
// everything when the home directory is unknown.
func expandHome(p string) string {
	if p != "~" && !strings.HasPrefix(p, "~/") && (hostOS != "windows" || !strings.HasPrefix(p, `~\`)) {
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

// hostOS is runtime.GOOS; tests set it to cover other systems.
var hostOS = runtime.GOOS

// suggestedDownloadName is the local file name first offered for key. Control
// and direction characters show as visible escapes, so the file cannot hide
// its real name; on Windows the name is then made one Windows can create.
func suggestedDownloadName(key, goos string) string {
	name := clean(filepath.Base(key))
	if goos == "windows" {
		name = windowsSafeName(name)
	}
	return name
}

// windowsSafeName makes name usable as a Windows file name: the characters
// Windows forbids (including control characters and path separators) become
// "_", a trailing dot or space is dropped, and a reserved device name such as
// CON, NUL, COM1, CONIN$ or aux.txt gets a "_" prefix so it can't open a device.
func windowsSafeName(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, name)
	name = strings.TrimRight(name, ". ")
	if name == "" {
		return "_"
	}
	stem, _, _ := strings.Cut(name, ".")
	if windowsReserved(strings.TrimRight(stem, " ")) {
		name = "_" + name
	}
	return name
}

// windowsReserved reports a Windows device name, whatever its case: the
// names Go's own reserved list covers, including COM¹–³, LPT¹–³, CONIN$ and
// CONOUT$.
func windowsReserved(stem string) bool {
	s := strings.ToUpper(stem)
	switch s {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	if !strings.HasPrefix(s, "COM") && !strings.HasPrefix(s, "LPT") {
		return false
	}
	switch s[3:] {
	case "1", "2", "3", "4", "5", "6", "7", "8", "9", "¹", "²", "³":
		return true
	}
	return false
}
