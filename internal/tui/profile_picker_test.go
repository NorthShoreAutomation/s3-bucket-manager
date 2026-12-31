package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

func TestProfilePickerViewAndKeys(t *testing.T) {
	var choices []awsClient.ProfileChoice
	for i := 0; i < 30; i++ {
		choices = append(choices, awsClient.ProfileChoice{Name: fmt.Sprintf("work-%02d", i), Region: "us-west-2"})
	}
	p := newProfilePicker(choices, "work-29")
	p.Update(tea.WindowSizeMsg{Width: 60, Height: 12})
	check := func(want string) {
		t.Helper()
		view := ansi.Strip(p.View())
		for _, s := range []string{"Select AWS profile", "▸ " + want, "us-west-2", "Enter", "Esc"} {
			if !strings.Contains(view, s) {
				t.Fatalf("missing %q in %q", s, view)
			}
		}
		for _, line := range strings.Split(view, "\n") {
			if ansi.StringWidth(line) > 60 {
				t.Fatalf("row too wide: %q", line)
			}
		}
	}
	check("work-29")
	p.Update(tea.KeyMsg{Type: tea.KeyDown})
	check("work-00")
	p.Update(tea.KeyMsg{Type: tea.KeyDown})
	_, done := p.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if done == nil || p.chosen != "work-01" {
		t.Fatalf("selected %q", p.chosen)
	}
	for _, key := range []tea.KeyType{tea.KeyEsc, tea.KeyCtrlC} {
		cancel := newProfilePicker(choices, "gone")
		if !strings.Contains(ansi.Strip(cancel.View()), "▸ work-00") {
			t.Fatal("unknown saved profile should focus first choice")
		}
		if _, done := cancel.Update(tea.KeyMsg{Type: key}); done == nil || cancel.chosen != "" {
			t.Fatalf("cancel selected %q", cancel.chosen)
		}
	}
}

func TestPickProfileNoProfilesThenSingleProfile(t *testing.T) {
	dir, home := isolateConfig(t)
	path := filepath.Join(home, "test-config")
	t.Setenv("AWS_CONFIG_FILE", path)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(home, "none"))
	var out strings.Builder
	pick := func(keys string) (string, bool) {
		t.Helper()
		name, ok, err := PickProfile(t.Context(), strings.NewReader(keys), &out, "")
		if err != nil {
			t.Fatal(err)
		}
		return name, ok
	}
	if got, ok := pick("q"); !ok || got != "" || out.Len() != 0 {
		t.Fatalf("no shared profiles: got %q, continue %t, output %q", got, ok, out.String())
	}
	if err := os.WriteFile(path, []byte("[profile only]\nregion = us-east-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, ok := pick("q"); ok || got != "" {
		t.Fatalf("single profile skipped picker: %q, %t", got, ok)
	}
	assertEmptyDir(t, dir)
	if got, ok := pick("\r"); !ok || got != "only" {
		t.Fatalf("single profile selection: %q, %t", got, ok)
	}
	saved := filepath.Join(dir, "s3m", "last-profile")
	if data, err := os.ReadFile(saved); err != nil || strings.TrimSpace(string(data)) != "only" {
		t.Fatalf("remembered profile: %q, %v", data, err)
	}
	if info, err := os.Stat(saved); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("saved profile permissions: %v, %v", info, err)
	}
	if got, ok := pick("\x1b[B\r"); !ok || got != "" {
		t.Fatalf("automatic credentials without a default profile: %q, %t", got, ok)
	}
	if got, ok := pick("\r"); !ok || got != "" {
		t.Fatalf("remembered automatic credentials: %q, %t", got, ok)
	}
	if got, ok := pick("q"); ok || got != "" {
		t.Fatalf("cancel while automatic credentials highlighted: %q, %t", got, ok)
	}
}

func TestProfilePickerLabelsAutomaticCredentials(t *testing.T) {
	p := newProfilePicker([]awsClient.ProfileChoice{{Name: "work"}, {}}, "")
	if !strings.Contains(ansi.Strip(p.View()), "▸ Automatic (AWS credential chain)") {
		t.Fatal("missing label for automatic credentials")
	}
}
