package httpresolve

import "testing"

func TestRedactURL(t *testing.T) {
	cases := map[string]string{
		"https://bucket.s3.amazonaws.com/a/b.zip?X-Amz-Signature=SECRET&X-Amz-Credential=AKIA": "https://bucket.s3.amazonaws.com/a/b.zip?…",
		"https://user:pass@example.com/file":                                                   "https://example.com/file",
		"http://example.com:8080/x#frag":                                                       "http://example.com:8080/x",
		"https://example.com/x?":                                                               "https://example.com/x?…",
		"https://wetransfer.com/downloads/TRANSFERID/HASH1234":                                 "https://wetransfer.com/downloads/…",
		"https://we.tl/t-SHORTSECRET":                                                          "https://we.tl/…",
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
