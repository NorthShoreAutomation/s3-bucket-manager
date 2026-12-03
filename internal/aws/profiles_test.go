package aws

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const secretValue = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"

func TestListProfilesReadsSectionNamesFromBothFiles(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AWS_CONFIG_FILE", writeFile(t, dir, "config", `
# comment
[default]
region = us-east-1
[profile work]
region = us-west-2
role_arn = arn:aws:iam::111122223333:role/Admin
[ profile  spaced ]
[sso-session corp]
sso_start_url = https://example.awsapps.com/start
[services local]
[profile shared]
`))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", writeFile(t, dir, "credentials", `
[default]
aws_access_key_id = AKIAEXAMPLEEXAMPLE00
aws_secret_access_key = `+secretValue+`
[shared]
aws_secret_access_key=`+secretValue+`
[backup]
; comment
[zeta]
`))
	got, err := ListProfiles()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"default", "backup", "shared", "spaced", "work", "zeta"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("profiles = %v, want %v", got, want)
	}
	for _, name := range got {
		if strings.Contains(name, "EXAMPLE") || strings.Contains(name, "=") || strings.Contains(name, "https") {
			t.Fatalf("a value leaked into the list: %q", name)
		}
	}
}

func TestListProfilesDefaultsToTheHomeDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("AWS_CONFIG_FILE", "")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", "")
	if err := os.MkdirAll(filepath.Join(home, ".aws"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(home, ".aws"), "config", "[profile from-config]\n")
	writeFile(t, filepath.Join(home, ".aws"), "credentials", "[from-credentials]\n")
	got, err := ListProfiles()
	if err != nil || !reflect.DeepEqual(got, []string{"from-config", "from-credentials"}) {
		t.Fatalf("profiles = %v, %v", got, err)
	}
}

func TestListProfilesWithoutFilesIsEmpty(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "missing-config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "missing-credentials"))
	got, err := ListProfiles()
	if err != nil || len(got) != 0 {
		t.Fatalf("profiles = %v, %v", got, err)
	}
}

func TestListProfilesCapsTheBytesReadAndTheCount(t *testing.T) {
	dir := t.TempDir()
	var b strings.Builder
	b.WriteString("[profile early]\n")
	for b.Len() < maxProfileFileBytes {
		b.WriteString("# padding padding padding padding padding padding padding\n")
	}
	b.WriteString("[profile late]\n")
	t.Setenv("AWS_CONFIG_FILE", writeFile(t, dir, "config", b.String()))
	b.Reset()
	for i := 0; i < maxProfiles+50; i++ {
		b.WriteString("[p" + strings.Repeat("x", i%7) + string(rune('a'+i%26)) + itoa(i) + "]\n")
	}
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", writeFile(t, dir, "credentials", b.String()))
	got, err := ListProfiles()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) > maxProfiles {
		t.Fatalf("%d profiles, cap is %d", len(got), maxProfiles)
	}
	for _, name := range got {
		if name == "late" {
			t.Fatal("read past the size cap")
		}
	}
	if got[0] != "early" && !contains(got, "early") {
		t.Fatalf("early profile missing: %v", got[:5])
	}
}

func TestListProfilesStripsControlCharacters(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AWS_CONFIG_FILE", writeFile(t, dir, "config", "[profile evil\x1b[2Jname]\n[profile \x07]\n"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "none"))
	got, err := ListProfiles()
	if err != nil || !reflect.DeepEqual(got, []string{"evil[2Jname"}) {
		t.Fatalf("profiles = %q, %v", got, err)
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var digits []byte
	for ; i > 0; i /= 10 {
		digits = append([]byte{byte('0' + i%10)}, digits...)
	}
	return string(digits)
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
