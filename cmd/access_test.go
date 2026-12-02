package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/model"
)

func TestAccessShowReportsUnknownWhenPolicyUnreadable(t *testing.T) {
	unreadable := fmt.Errorf("could not read bucket policy for %q: %w: %w", "b", awsClient.ErrPolicyUnreadable, errors.New("api error AccessDenied: Access Denied"))
	accesses := []model.PrefixAccess{{Prefix: "docs/"}, {Prefix: "images/"}}
	var out, warnings bytes.Buffer
	if err := writePrefixAccess(&out, &warnings, accesses, unreadable, false); err != nil {
		t.Fatalf("unreadable policy must not fail show: %v", err)
	}
	for _, want := range []string{"docs/", "images/", "unknown"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "private") || strings.Contains(out.String(), "PUBLIC") {
		t.Fatalf("claimed a known state:\n%s", out.String())
	}
	if got := strings.Count(warnings.String(), "\n"); got != 1 || !strings.Contains(warnings.String(), "not readable with these credentials") {
		t.Fatalf("expected one note line, got %q", warnings.String())
	}

	out.Reset()
	warnings.Reset()
	if err := writePrefixAccess(&out, &warnings, accesses, unreadable, true); err != nil {
		t.Fatal(err)
	}
	var decoded []map[string]any
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded) != 2 || decoded[0]["Known"] != false || decoded[0]["Prefix"] != "docs/" {
		t.Fatalf("json: %v", decoded)
	}
}

func TestAccessShowKnownAndFailingPolicy(t *testing.T) {
	var out, warnings bytes.Buffer
	known := []model.PrefixAccess{{Prefix: "pub/", IsPublic: true, Known: true}, {Prefix: "priv/", Known: true}}
	if err := writePrefixAccess(&out, &warnings, known, nil, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "PUBLIC") || !strings.Contains(out.String(), "private") || warnings.Len() != 0 {
		t.Fatalf("known output: %s / %s", out.String(), warnings.String())
	}
	if err := writePrefixAccess(&out, &warnings, nil, errors.New("throttled"), false); err == nil {
		t.Fatal("other policy failures must still fail")
	}
}
