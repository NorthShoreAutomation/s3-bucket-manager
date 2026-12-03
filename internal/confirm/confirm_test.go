package confirm

import (
	"bytes"
	"strings"
	"testing"
)

func TestMatches(t *testing.T) {
	cases := []struct {
		tier        Tier
		want, typed string
		ok          bool
	}{
		{Review, "", "", true},
		{TypeYes, "", "yes", true},
		{TypeYes, "", "YES", true},
		{TypeYes, "", " Yes ", true},
		{TypeYes, "", "y", false},
		{TypeYes, "", "", false},
		{TypeName, "my-bucket", "my-bucket", true},
		{TypeName, "my-bucket", "My-Bucket", false},
		{TypeName, "my-bucket", "my-bucket ", false},
		{TypeName, "my-bucket", "y", false},
		{TypeName, "Report.PDF", "report.pdf", false},
		{TypeName, "trailing ", "trailing ", true},
		{TypeName, "", "", false},
		// A name with control characters can be typed as it is shown.
		{TypeName, "evil\x1b[2J", `evil\x1b[2J`, true},
	}
	for _, c := range cases {
		if got := Matches(c.tier, c.want, c.typed); got != c.ok {
			t.Errorf("Matches(%v, %q, %q) = %v, want %v", c.tier, c.want, c.typed, got, c.ok)
		}
	}
}

func TestPromptTypesTheName(t *testing.T) {
	var out bytes.Buffer
	ok, err := Prompt(strings.NewReader("my-bucket\n"), &out, "Delete bucket \"my-bucket\"? This cannot be undone.", TypeName, "my-bucket")
	if err != nil || !ok {
		t.Fatalf("Prompt = %v, %v", ok, err)
	}
	if !strings.Contains(out.String(), "Type my-bucket to confirm: ") {
		t.Fatalf("prompt = %q", out.String())
	}
	for _, typed := range []string{"y\n", "Y\n", "\n", "MY-BUCKET\n", ""} {
		if ok, _ := Prompt(strings.NewReader(typed), &out, "q", TypeName, "my-bucket"); ok {
			t.Fatalf("%q confirmed a name prompt", typed)
		}
	}
	if ok, _ := Prompt(strings.NewReader("YES\r\n"), &out, "q", TypeYes, ""); !ok {
		t.Fatal("YES must confirm a yes prompt")
	}
	if ok, _ := Prompt(strings.NewReader("y\n"), &out, "q", TypeYes, ""); ok {
		t.Fatal("y must not confirm a yes prompt")
	}
}
