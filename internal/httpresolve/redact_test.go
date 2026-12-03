package httpresolve

import (
	"strings"
	"testing"
)

func TestRedactURL(t *testing.T) {
	cases := map[string]string{
		"https://bucket.s3.amazonaws.com/a/b.zip?X-Amz-Signature=SECRET&X-Amz-Credential=AKIA": "https://bucket.s3.amazonaws.com/a/b.zip?…",
		"https://user:pass@example.com/file":                                                   "https://example.com/file",
		"http://example.com:8080/x#frag":                                                       "http://example.com:8080/x",
		"https://example.com/x?":                                                               "https://example.com/x?…",
		"https://wetransfer.com/downloads/TRANSFERID/HASH1234":                                 "https://wetransfer.com/downloads/…",
		"https://we.tl/t-SHORTSECRET":                                                          "https://we.tl/…",
		"https://WE.TL/t-SHORTSECRET":                                                          "https://WE.TL/…",
		"https://we.tl.:443/t-SHORTSECRET":                                                     "https://we.tl.:443/…",
		"https://WeTransfer.com/downloads/TID/HASH1234":                                        "https://WeTransfer.com/downloads/…",
		"https://x.wetransfer.com/downloads/TID/RECIP/HASH9876":                                "https://x.wetransfer.com/downloads/…",
		"https://example.com/%1b%5b2Jevil":                                                     "https://example.com/%1b%5b2Jevil",
		"://bad url with secret?token=SECRET":                                                  "(unparseable URL)",
		"":                                                                                     "",
	}
	for in, want := range cases {
		if got := RedactURL(in); got != want {
			t.Errorf("RedactURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestRedactURLAgreesWithIsWeTransferLink checks that every host treated as
// WeTransfer for key derivation has its path redacted, and no other.
func TestRedactURLAgreesWithIsWeTransferLink(t *testing.T) {
	for _, host := range []string{"ｗｅ.ｔｌ", "ｗｅｔｒａｎｓｆｅｒ.com", "we.tl。", "we.tl", "WE.TL", "we.tl.", "we.tl:443", "wetransfer.com", "WETRANSFER.COM", "x.wetransfer.com.",
		"wetransfer.com:8443", "notwe.tl", "we.tl.example.com", "evilwetransfer.com", "example.com"} {
		redacted := !strings.Contains(RedactURL("https://"+host+"/downloads/a/SECRET"), "SECRET")
		if redacted != PathIsSecret(host) {
			t.Errorf("%s: path redacted = %v, PathIsSecret = %v", host, redacted, PathIsSecret(host))
		}
	}
}

// A host with non-ASCII characters may be a disguised WeTransfer host:
// Go's dialer maps fullwidth "ｗｅ.ｔｌ" to "we.tl". Its path and query are
// hidden whole.
func TestRedactURLHidesPathOfNonASCIIHosts(t *testing.T) {
	cases := map[string]string{
		"https://ｗｅ.ｔｌ/t-Secret":                             "https://ｗｅ.ｔｌ/…",
		"https://ｗｅｔｒａｎｓｆｅｒ.com/downloads/ID/HASH":           "https://ｗｅｔｒａｎｓｆｅｒ.com/…",
		"https://we.tl%E3%80%82/t-Secret?x=QUERY":            "https://we.tl。/…?…",
		"https://b\u00fccher.example/file.zip?sig=SIGNATURE": "https://b\u00fccher.example/…?…",
	}
	for in, want := range cases {
		if got := RedactURL(in); got != want {
			t.Errorf("RedactURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// RedactURL returns raw text; it is escaped once, where it is shown.
func TestRedactURLDoesNotEscape(t *testing.T) {
	in := "https://a\u200bb.example/x?q=1"
	if got, want := RedactURL(in), "https://a\u200bb.example/…?…"; got != want {
		t.Errorf("RedactURL(%q) = %q, want %q", in, got, want)
	}
}
