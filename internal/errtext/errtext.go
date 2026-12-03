// Package errtext turns errors into the one plain line s3m shows for them,
// in the CLI and in the TUI. It owns all of s3m's error wording; the aws
// package only classifies failures (aws.Explain).
//
// Every line is free of request IDs, host IDs, ARNs and account IDs. It is
// not escaped for a terminal: callers still pass it through safetext.
package errtext

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/aws/smithy-go"

	"github.com/dcorbell/s3m/internal/aws"
)

// Line returns one plain line for err. retry is how the reader retries, such
// as "press r" in the TUI or "retry" in the CLI; it completes sentences like
// "Wait and <retry>.".
//
// s3m's typed errors get their own wording. Context that s3m wrapped around
// an AWS failure, such as which step stopped, is kept around the plain
// message of that failure.
func Line(err error, retry string) string {
	return lineWithin(err, retry, maxMessageCols)
}

// LineWide is Line without the status-bar width limit on the AWS message,
// for the command line, where long messages wrap instead.
func LineWide(err error, retry string) string {
	return lineWithin(err, retry, 0)
}

// lineWithin is Line with AWS messages cut to cols columns; 0 means no limit.
func lineWithin(err error, retry string, cols int) string {
	if err == nil {
		return ""
	}
	// line scrubs what it takes from err, but an identifier can be split
	// across a %w boundary, so the assembled line is scrubbed again.
	return strings.TrimSpace(scrub(line(err, retry, cols)))
}

func line(err error, retry string, cols int) string {
	if parts := joined(err); parts != nil {
		var lines []string
		for _, e := range parts {
			if l := strings.TrimSpace(oneLine(line(e, retry, cols))); l != "" {
				lines = append(lines, l)
			}
		}
		return strings.Join(lines, "; ")
	}
	switch carriedSentinel(err) {
	case aws.ErrIAMAccessDenied:
		return aws.ErrIAMAccessDenied.Error()
	case aws.ErrPolicyUnreadable:
		return PolicyUnreadable(err) + "."
	case aws.ErrDestinationUnverifiable:
		return "Can't check the destination: " + message(err, retry, cols)
	}
	if text, ok := typed(err, retry, cols); ok {
		return text
	}
	if isLeaf(err) {
		return message(err, retry, cols)
	}
	if text, ok := peel(err, retry, cols); ok {
		return text
	}
	if IsAWS(err) {
		return message(err, retry, cols)
	}
	return scrub(err.Error())
}

var sentinels = []error{aws.ErrIAMAccessDenied, aws.ErrPolicyUnreadable, aws.ErrDestinationUnverifiable}

// carriedSentinel returns the sentinel err is, or pairs with its cause (as
// in fmt.Errorf("…: %w: %w", sentinel, cause)), or nil. It does not search
// the whole chain, so context wrapped further out is kept by peel.
func carriedSentinel(err error) error {
	parts := []error{err}
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		parts = append(parts, multi.Unwrap()...)
	}
	for _, part := range parts {
		for _, s := range sentinels {
			if part == s {
				return s
			}
		}
	}
	return nil
}

// typed words s3m's own error types. It looks at err itself, not its chain,
// so context wrapped around a typed error is kept by peel.
func typed(err error, retry string, cols int) (string, bool) {
	if o, ok := outcomeOf(err, retry, cols); ok {
		return o.Done + " " + o.NotDone + " " + o.Next, true
	}
	switch e := err.(type) {
	case *aws.CredentialProcessError:
		return credentialProcessMessage(e, retry), true
	case *aws.NotManagedUserError:
		if e.Err == nil {
			return scrub(fmt.Sprintf("User %q is not managed by s3m (no %s tag), so nothing was changed.", e.Username, aws.ManagedTag)), true
		}
		return scrub(fmt.Sprintf("Could not confirm that user %q is managed by s3m, so nothing was changed: ", e.Username)) + message(e.Err, retry, cols), true
	case *aws.SummaryError:
		noun := "users"
		if e.Count == 1 {
			noun = "user"
		}
		return scrub(fmt.Sprintf("%s for %d %s: ", e.What, e.Count, noun)) + message(e.First, retry, cols), true
	case *aws.CustomisedPolicyError:
		return scrub(e.Error() + ". Customised policy — edit in IAM."), true
	case *aws.ForeignPublicStatementsError:
		return scrub(e.Error() + "."), true
	}
	return "", false
}

// PolicyUnreadable explains a denied bucket policy read without the raw
// error. It has no full stop, so callers can add to it.
func PolicyUnreadable(err error) string {
	action := "s3:GetBucketPolicy"
	if f := aws.Explain(err); f != nil && f.Action != "" {
		action = f.Action
	}
	return "Bucket policy not readable with these credentials (" + scrub(action) + ")"
}

// Outcome is what a failure that stopped partway did and did not do, and
// what to do next. Each field is a full sentence with its label ("Done: ").
type Outcome struct {
	Title, Done, NotDone, Next string
}

// Partial returns the outcome of a partial failure anywhere in err's chain.
func Partial(err error, retry string) (Outcome, bool) {
	var userCreate *aws.PartialUserCreationError
	var userDelete *aws.PartialUserDeletionError
	var bucketCreate *aws.PartialBucketCreationError
	switch {
	case errors.As(err, &userCreate):
		return outcomeOf(userCreate, retry, maxMessageCols)
	case errors.As(err, &userDelete):
		return outcomeOf(userDelete, retry, maxMessageCols)
	case errors.As(err, &bucketCreate):
		return outcomeOf(bucketCreate, retry, maxMessageCols)
	}
	return Outcome{}, false
}

func outcomeOf(err error, retry string, cols int) (Outcome, bool) {
	switch e := err.(type) {
	case *aws.PartialUserCreationError:
		return Outcome{
			Title:   "User creation stopped partway",
			Done:    scrub(fmt.Sprintf("Done: user %q was created.", e.Username)),
			NotDone: scrub(fmt.Sprintf("Not done: %s failed. ", e.Step)) + sentence(lineWithin(e.Err, retry, cols)),
			Next:    "Next: review the user in IAM before retrying. Creating it again will fail because it exists.",
		}, true
	case *aws.PartialUserDeletionError:
		done := "nothing"
		if len(e.Completed) > 0 {
			done = strings.Join(e.Completed, ", ")
		}
		return Outcome{
			Title:   "Deletion stopped partway",
			Done:    scrub("Done: " + done + "."),
			NotDone: scrub(fmt.Sprintf("Not done: stopped at %s. ", e.Step)) + sentence(lineWithin(e.Err, retry, cols)) + scrub(fmt.Sprintf(" The user %q still exists.", e.Username)),
			Next:    "Next: fix the cause, then delete the user again.",
		}, true
	case *aws.PartialBucketCreationError:
		return Outcome{
			Title:   "Bucket created partway",
			Done:    scrub(fmt.Sprintf("Done: bucket %q was created.", e.Bucket)),
			NotDone: "Not done: public access setup failed. " + sentence(lineWithin(e.Err, retry, cols)),
			Next:    "Next: inspect the bucket's public access settings before retrying.",
		}, true
	}
	return Outcome{}, false
}

// sentence ends line with a full stop so another sentence can follow.
func sentence(line string) string {
	if line == "" || strings.HasSuffix(line, ".") || strings.HasSuffix(line, "...") {
		return line
	}
	return line + "."
}

// Sentence is sentence for callers outside the package.
func Sentence(line string) string { return sentence(line) }

// joined returns the parts of an errors.Join, or nil.
func joined(err error) []error {
	multi, ok := err.(interface{ Unwrap() []error })
	if !ok {
		return nil
	}
	parts := multi.Unwrap()
	texts := make([]string, len(parts))
	for i, e := range parts {
		texts[i] = e.Error()
	}
	if err.Error() != strings.Join(texts, "\n") {
		return nil // fmt.Errorf with several %w: peel handles it
	}
	return parts
}

// isLeaf reports whether err itself is an AWS SDK failure.
func isLeaf(err error) bool {
	switch err.(type) {
	case *aws.Failure, *smithy.OperationError:
		return true
	}
	_, ok := err.(smithy.APIError)
	return ok
}

// IsAWS reports whether err's chain holds an AWS SDK failure.
func IsAWS(err error) bool {
	var op *smithy.OperationError
	var api smithy.APIError
	var failure *aws.Failure
	var helper *aws.CredentialProcessError
	return errors.As(err, &op) || errors.As(err, &api) || errors.As(err, &failure) || errors.As(err, &helper)
}

// peel keeps the text a wrapper adds around the errors it wraps and words
// each wrapped error with line. It fails when the wrapped text cannot be
// found in the wrapper's text. The wrapper text is not scrubbed here: an
// identifier can straddle the boundary, so Line scrubs the whole line.
func peel(err error, retry string, cols int) (string, bool) {
	var inner []error
	switch w := err.(type) {
	case interface{ Unwrap() error }:
		if e := w.Unwrap(); e != nil {
			inner = []error{e}
		}
	case interface{ Unwrap() []error }:
		inner = w.Unwrap()
	}
	if len(inner) == 0 {
		return "", false
	}
	text := err.Error()
	var b strings.Builder
	for i, e := range inner {
		raw := e.Error()
		at := strings.Index(text, raw)
		if at < 0 || raw == "" {
			return "", false
		}
		literal := text[:at]
		if i == 0 && IsAWS(e) {
			literal = dropRestated(literal)
		}
		b.WriteString(literal) // Line scrubs the assembled text
		b.WriteString(line(e, retry, cols))
		text = text[at+len(raw):]
		if strings.HasSuffix(b.String(), ".") {
			text = strings.TrimPrefix(text, ".")
		}
	}
	b.WriteString(text)
	return b.String(), true
}

// restated is a leading "could not <do something>: " clause. It only
// restates the failed operation, which the plain AWS message already names.
// It is anchored at the start, so text inside a quoted name later in the
// wrapper is never touched.
var restated = regexp.MustCompile(`^(?i)could not (?:[^:"]|"(?:[^"\\]|\\.)*")*: `)

func dropRestated(prefix string) string {
	for {
		next := restated.ReplaceAllString(prefix, "")
		if next == prefix {
			return prefix
		}
		prefix = next
	}
}

// requestIDs matches a request or host ID with the separator after it. An
// ID ends at a comma, a line break or the end of the text, so the lines
// after it are kept.
const requestIDs = `(RequestID|HostID): [^,\r\n]*,? ?`

var (
	noisePattern = regexp.MustCompile(`operation error [^:,]+: [^,]+, |https? response error StatusCode: \d+, |` + requestIDs + `|api error [^:]*: `)
	idPattern    = regexp.MustCompile(requestIDs)
	arnPattern   = regexp.MustCompile(`"?arn:aws[a-zA-Z-]*:\S*`)
	digitRun     = regexp.MustCompile(`\d+`)
	hostPattern  = regexp.MustCompile(`[A-Za-z0-9.-]+`)
	spacePattern = regexp.MustCompile(`\s+`)
)

// scrub removes SDK noise, request and host IDs, ARNs and account IDs, and
// collapses whitespace to single spaces. It does not trim, so pieces of a
// line can be scrubbed separately.
func scrub(s string) string {
	s = noisePattern.ReplaceAllString(s, "")
	s = arnPattern.ReplaceAllString(s, "<resource>")
	s = scrubAccounts(s)
	return oneLine(s)
}

// ScrubIDs removes request and host IDs and replaces ARNs and account IDs
// in s, as Line does, but keeps the rest of s as it is: the SDK's operation,
// status and error code, line breaks and length. It is for showing a full
// error message. The result is not escaped for a terminal.
func ScrubIDs(s string) string {
	s = idPattern.ReplaceAllString(s, "")
	s = arnPattern.ReplaceAllString(s, "<resource>")
	return scrubAccounts(s)
}

// scrubAccounts replaces account IDs: runs of exactly 12 digits that stand
// alone. A run inside a name, such as the timestamp in
// "backup-202612031030.tar" or "report_202612031200.csv", is part of that
// name and kept, except inside an AWS hostname such as
// "myap-123456789012.s3-accesspoint.us-east-1.amazonaws.com" or right after
// "account", as in "account.123456789012": there it is an account ID. Account
// IDs inside ARNs are removed with the ARN.
func scrubAccounts(s string) string {
	runs := digitRun.FindAllStringIndex(s, -1)
	if len(runs) == 0 {
		return s
	}
	hosts := awsHosts(s)
	var b strings.Builder
	last := 0
	for _, r := range runs {
		if r[1]-r[0] != 12 {
			continue
		}
		for len(hosts) > 0 && hosts[0][1] <= r[0] {
			hosts = hosts[1:]
		}
		inHost := len(hosts) > 0 && hosts[0][0] <= r[0]
		if !inHost && !afterAccount(s, r[0]) && inName(s, r[0], r[1]) {
			continue
		}
		b.WriteString(s[last:r[0]])
		b.WriteString("<account>")
		last = r[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

// awsDomains are the parent domains of AWS service endpoints, including S3
// Control, access point and multi-region access point hosts.
var awsDomains = []string{".amazonaws.com", ".amazonaws.com.cn", ".api.aws", ".on.aws"}

// awsHosts returns the spans of s, in order, that are AWS hostnames: runs of
// letters, digits, '.' and '-' that end in one of awsDomains. A full stop
// after the host, as at the end of a sentence, is not part of it.
func awsHosts(s string) [][]int {
	var hosts [][]int
	for _, span := range hostPattern.FindAllStringIndex(s, -1) {
		host := strings.TrimRight(s[span[0]:span[1]], ".")
		for _, domain := range awsDomains {
			if len(host) > len(domain) && strings.EqualFold(host[len(host)-len(domain):], domain) {
				hosts = append(hosts, []int{span[0], span[0] + len(host)})
				break
			}
		}
	}
	return hosts
}

// afterAccount reports whether s[:start] ends in "account", optionally
// followed by '.', '-' or '_', in any case. A 12-digit run there is an
// account ID, not a timestamp.
func afterAccount(s string, start int) bool {
	prefix := s[:start]
	if n := len(prefix); n > 0 && strings.ContainsRune(".-_", rune(prefix[n-1])) {
		prefix = prefix[:n-1]
	}
	const word = "account"
	return len(prefix) >= len(word) && strings.EqualFold(prefix[len(prefix)-len(word):], word)
}

// inName reports whether s[start:end] is joined to a name: a letter, digit,
// '_' or '-' right next to it, or a '.' that continues into one (a file
// extension, or a dotted name before it). A '.' that ends a sentence does not
// count.
func inName(s string, start, end int) bool {
	nameChar := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-'
	}
	if start > 0 {
		before, size := utf8.DecodeLastRuneInString(s[:start])
		if nameChar(before) {
			return true
		}
		if before == '.' && start-size > 0 {
			if r, _ := utf8.DecodeLastRuneInString(s[:start-size]); nameChar(r) {
				return true
			}
		}
	}
	if end < len(s) {
		after, size := utf8.DecodeRuneInString(s[end:])
		if nameChar(after) {
			return true
		}
		if after == '.' && end+size < len(s) {
			if r, _ := utf8.DecodeRuneInString(s[end+size:]); nameChar(r) {
				return true
			}
		}
	}
	return false
}

// oneLine collapses whitespace to single spaces and drops every other control
// character (ESC, BEL, DEL, C1), so error text is safe to print on a terminal.
func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, spacePattern.ReplaceAllString(s, " "))
}
