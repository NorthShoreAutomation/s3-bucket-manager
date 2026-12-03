package aws

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

// Limits for reading the shared AWS files. Profiles past them are ignored.
const (
	maxProfileFileBytes = 1 << 20
	maxProfiles         = 200
	maxProfileNameBytes = 128
)

// ListProfiles returns the profile names in the shared config file
// ([default] and [profile name]) and the shared credentials file ([name]),
// deduplicated and sorted with "default" first. It honours AWS_CONFIG_FILE
// and AWS_SHARED_CREDENTIALS_FILE, defaulting to ~/.aws/config and
// ~/.aws/credentials. Missing files are not an error.
//
// Only section headers are read: every other line, including keys and
// secrets, is skipped during the line scan and never kept. At most 1 MiB of
// each file and 200 profiles are read. Control characters are removed from
// names.
func ListProfiles() ([]string, error) {
	configPath, credentialsPath, err := sharedFilePaths()
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var names []string
	add := func(name string) {
		if name == "" || seen[name] || len(names) >= maxProfiles {
			return
		}
		seen[name] = true
		names = append(names, name)
	}
	var errs []error
	for _, file := range []struct {
		path   string
		config bool
	}{{configPath, true}, {credentialsPath, false}} {
		if err := scanSections(file.path, file.config, add); err != nil {
			errs = append(errs, err)
		}
	}
	sort.Slice(names, func(i, j int) bool {
		if (names[i] == "default") != (names[j] == "default") {
			return names[i] == "default"
		}
		return names[i] < names[j]
	})
	return names, errors.Join(errs...)
}

func sharedFilePaths() (config, credentials string, err error) {
	config = os.Getenv("AWS_CONFIG_FILE")
	credentials = os.Getenv("AWS_SHARED_CREDENTIALS_FILE")
	if config != "" && credentials != "" {
		return config, credentials, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	if config == "" {
		config = filepath.Join(home, ".aws", "config")
	}
	if credentials == "" {
		credentials = filepath.Join(home, ".aws", "credentials")
	}
	return config, credentials, nil
}

// scanSections calls add with each profile section name in path. In the
// config file only [default] and [profile name] are profiles.
func scanSections(path string, config bool, add func(string)) error {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	scanner := bufio.NewScanner(io.LimitReader(f, maxProfileFileBytes))
	scanner.Buffer(make([]byte, 0, 4096), maxProfileFileBytes)
	for scanner.Scan() {
		// Look at the line in place; only a header's name is copied out.
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) < 2 || line[0] != '[' || line[len(line)-1] != ']' {
			continue
		}
		header := strings.TrimSpace(string(line[1 : len(line)-1]))
		name := header
		if config {
			fields := strings.Fields(header)
			switch {
			case header == "default":
			case len(fields) == 2 && fields[0] == "profile":
				name = fields[1]
			default:
				continue // sso-session, services and other sections
			}
		}
		if name = sanitizeProfileName(name); name != "" {
			add(name)
		}
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, bufio.ErrTooLong) {
		return err
	}
	return nil
}

// sanitizeProfileName drops control characters and caps the length.
func sanitizeProfileName(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if len(name) > maxProfileNameBytes {
		return ""
	}
	return name
}
