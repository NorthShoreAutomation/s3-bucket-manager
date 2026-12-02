// Package secretfile writes credential files without ever overwriting an
// existing file or following a symlink.
package secretfile

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// CredentialPath returns ~/<username>-<keyID>-credentials.json. It fails when
// the home directory cannot be resolved, so a caller never falls back to the
// working directory.
func CredentialPath(username, keyID string) (string, error) {
	home, err := os.UserHomeDir()
	if err == nil && home == "" {
		err = errors.New("home directory is empty")
	}
	if err != nil {
		return "", fmt.Errorf("could not resolve home directory: %w", err)
	}
	// AWS names cannot contain path separators. Replace them defensively for imports and tests.
	safe := func(value string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' {
				return r
			}
			return '_'
		}, value)
	}
	return filepath.Join(home, fmt.Sprintf("%s-%s-credentials.json", safe(username), safe(keyID))), nil
}

// SaveCredentials writes the key to a new file at path with mode 0600. It
// fails if anything already exists at path, including a symlink (O_EXCL), and
// removes the file if the write does not complete.
func SaveCredentials(path, username, keyID, secret string) error {
	data, err := json.MarshalIndent(map[string]string{"username": username, "access_key_id": keyID, "secret_access_key": secret}, "", "  ")
	if err != nil {
		return fmt.Errorf("could not encode credentials: %w", err)
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("could not save credentials; choose a new path: %w", err)
	}
	if _, err = file.Write(data); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return fmt.Errorf("could not write credentials: %w", err)
	}
	if err = file.Close(); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("could not close credentials file: %w", err)
	}
	return nil
}
