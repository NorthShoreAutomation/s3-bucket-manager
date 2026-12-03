// Package partsize picks S3 multipart part sizes for disk uploads (TUI)
// and URL copies (httpcopy). It has no dependencies, so httpcopy does not
// need the aws client.
package partsize

// Auto returns an appropriate S3 multipart part size for the given
// content length, keeping the part count comfortably under the 10,000-part
// S3 cap. Pass 0 or negative for unknown size.
func Auto(contentLength int64) int64 {
	const (
		minPart      = 64 << 20  // 64 MiB, S3 minimum for non-final parts
		fallbackPart = 256 << 20 // 256 MiB when size is unknown
		safetyDiv    = 9500      // stay well under the 10,000-part S3 cap
	)
	if contentLength <= 0 {
		return fallbackPart
	}
	computed := (contentLength + safetyDiv - 1) / safetyDiv
	if computed < minPart {
		return minPart
	}
	return computed
}
