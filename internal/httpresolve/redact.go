package httpresolve

import (
	"net/url"
	"strings"

	"github.com/dcorbell/s3m/internal/safetext"
)

// RedactURL is rawURL as it may be shown in output and error text: the
// scheme, host and path, without user info, query or fragment. A query is
// marked "?…" because it often holds a signature or token (presigned S3
// and CloudFront links). A WeTransfer link's path holds its security hash,
// so only its first segment is kept. The result is passed through
// safetext.Clean. Callers keep the raw URL for requests.
func RedactURL(rawURL string) string {
	if rawURL == "" {
		return ""
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "(unparseable URL)"
	}
	path := u.EscapedPath()
	if (isWeTransferHost(u.Host) || isWeTransferShortHost(u.Host)) && strings.Trim(path, "/") != "" {
		path = "/…"
		if strings.HasPrefix(u.Path, "/downloads/") {
			path = "/downloads/…"
		}
	}
	out := u.Scheme + "://" + u.Host + path
	if u.RawQuery != "" || u.ForceQuery {
		out += "?…"
	}
	return safetext.Clean(out)
}

// isWeTransferShortHost reports whether host is WeTransfer's link
// shortener, whose whole path is the secret.
func isWeTransferShortHost(host string) bool {
	if i := strings.IndexByte(host, ':'); i != -1 {
		host = host[:i]
	}
	return host == "we.tl"
}
