package tui

import (
	"regexp"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/dcorbell/s3m/internal/buildinfo"
)

// topBar is "s3m" (with a dim "dev" tag on development builds) on the
// left, and "<identity> · <access summary> · profile <name>" on the right.
// The bucket is not repeated: the panel's s3:// line shows where you are.
func (a App) topBar(width int) string {
	identity, profile := "", "default"
	if a.client != nil {
		identity = callerIdentityName(a.client.CallerARN)
		if a.client.Profile != "" {
			profile = clean(a.client.Profile)
		}
	}
	return topBarLine(isDevVersion(buildinfo.Version), identity, a.accessSummary(), profile, width)
}

// callerIdentityName is the name to show for the caller ARN: the IAM user
// name, the role name of an assumed role, the federated user name, or
// "root". Empty when the ARN is unknown.
func callerIdentityName(arn string) string {
	_, resource, ok := strings.Cut(arn, ":"+"iam::")
	if !ok {
		_, resource, ok = strings.Cut(arn, ":sts::")
	}
	if !ok {
		return ""
	}
	// resource is "<account>:<type>/<path...>/<name>" or "<account>:root".
	_, resource, _ = strings.Cut(resource, ":")
	kind, rest, _ := strings.Cut(resource, "/")
	switch kind {
	case "root":
		return "root"
	case "user", "federated-user":
		if slash := strings.LastIndex(rest, "/"); slash >= 0 {
			rest = rest[slash+1:]
		}
		return clean(rest)
	case "assumed-role":
		role, _, _ := strings.Cut(rest, "/")
		return clean(role)
	case "role":
		if slash := strings.LastIndex(rest, "/"); slash >= 0 {
			rest = rest[slash+1:]
		}
		return clean(rest)
	}
	return ""
}

// topBarParts picks the right-hand parts that fit beside a left side
// leftWidth wide: the profile is dropped first, then the summary; the
// identity is never dropped. The profile shows only when it differs from
// the identity.
func topBarParts(identity, summary, profile string, leftWidth, width int) (withSummary, withProfile bool) {
	room := width - leftWidth - 2
	fits := func(parts ...string) bool {
		var kept []string
		for _, p := range parts {
			if p != "" {
				kept = append(kept, p)
			}
		}
		return ansi.StringWidth(strings.Join(kept, " · ")) <= room
	}
	showProfile := profile != "" && profile != identity
	switch {
	case showProfile && fits(identity, summary, "profile "+profile):
		return summary != "", true
	case fits(identity, summary):
		return summary != "", false
	}
	return false, false
}

// topBarLine renders the top bar. The level of access is coloured by its
// tone (green, blue for read-only, amber for a problem), but the words say
// the same; the identity is bold, separators and the profile dim.
func topBarLine(dev bool, identity string, summary accessSummary, profile string, width int) string {
	left := topBarBrandStyle.Render("s3m")
	if dev {
		left += " " + dimStyle.Render("dev")
	}
	withSummary, withProfile := topBarParts(identity, summary.label, profile, ansi.StringWidth(left), width)
	sep := dimStyle.Render(" · ")
	var parts []string
	if identity != "" {
		parts = append(parts, strongStyle.Render(identity))
	}
	if withSummary {
		parts = append(parts, summaryStyle(summary.tone).Render(summary.label))
	}
	if withProfile {
		parts = append(parts, dimStyle.Render("profile "+profile))
	}
	return topBar(left, strings.Join(parts, sep), width)
}

// isDevVersion reports whether version is a development build: the
// default "dev", a "-dev" pre-release, a git describe "-g<sha>", or a dirty
// tree.
func isDevVersion(version string) bool {
	return version == "dev" || strings.Contains(version, "-dev") || strings.Contains(version, "dirty") || gitDescribe.MatchString(version)
}

var gitDescribe = regexp.MustCompile(`-g[0-9a-f]{7,}`)

// accessSummary summarises access for the open bucket and folder, or for the
// account outside a bucket.
func (a App) accessSummary() accessSummary {
	bucket, prefix := "", ""
	if a.screen == screenBuckets || a.screen == screenBucketDetail {
		bucket, prefix = a.buckets.openScope()
	}
	if bucket == "" {
		return a.buckets.accountSummary(a.access)
	}
	return a.access.summary(bucket, prefix)
}
