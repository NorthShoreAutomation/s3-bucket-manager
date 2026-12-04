package errtext

import (
	"errors"
	"fmt"
	"strings"

	"github.com/aws/smithy-go"

	"github.com/dcorbell/s3m/internal/aws"
)

// maxMessageCols is the widest Message, so it fits a status bar.
const maxMessageCols = 76

// Message returns one short plain line for the AWS failure behind err. It
// describes only that failure, not context wrapped around it; use Line for
// that. retry completes "Renew them and <retry>." and "Wait and <retry>.".
func Message(err error, retry string) string {
	return message(err, retry, maxMessageCols)
}

// message is Message cut to cols columns; 0 means no limit.
func message(err error, retry string, cols int) string {
	var helper *aws.CredentialProcessError
	if errors.As(err, &helper) {
		return credentialProcessMessage(helper, retry)
	}
	f := aws.Explain(err)
	if f == nil {
		return ""
	}
	switch f.Kind {
	case aws.KindDenied:
		return deniedMessage(f, cols)
	case aws.KindCredentials:
		return "AWS credentials are invalid or expired. Renew them and " + retry + "."
	case aws.KindWrongRegion:
		// s3m already retries in the bucket's region where it can. The CLI
		// adds its own --region hint.
		if region := aws.WrongRegion(err); region != "" {
			return "This bucket is in " + region + "."
		}
		return "This bucket is in another region."
	case aws.KindThrottled:
		return "AWS is throttling requests. Wait and " + retry + "."
	case aws.KindPrecondition:
		return "The object changed during the upload check. Review and retry."
	}
	return otherMessage(f, cols)
}

// credentialProcessMessage words a credential_process that failed while
// the TUI kept it off the terminal: it may have needed input, or failed for
// another reason (not found, bad output, a timeout). It is not cut to a
// width: the profile name and the way out both matter.
func credentialProcessMessage(e *aws.CredentialProcessError, retry string) string {
	return scrub(fmt.Sprintf("Profile %q: its credential_process failed while s3m was running and can't prompt here. ", e.Profile)) +
		"Refresh the credentials outside s3m (for example, aws sso login) and " + retry + "."
}

func deniedMessage(f *aws.Failure, cols int) string {
	verb := aws.OpVerb(f.Op)
	if verb == "" {
		verb = "Action"
	}
	if f.Reason == aws.ReasonBlockPublicAccess {
		return fit(cols, verb+" not permitted: Block Public Access prevents it.",
			"Not permitted: Block Public Access prevents it.")
	}
	if f.Action == "" {
		return verb + " not permitted with these credentials."
	}
	return fit(cols,
		verb+" not permitted: these credentials lack "+f.Action+".",
		verb+" not permitted: credentials lack "+f.Action+".",
		verb+" not permitted: needs "+f.Action+".",
		"Not permitted: these credentials lack "+f.Action+".",
		"Not permitted: missing "+f.Action+".",
	)
}

// fit returns the first candidate within cols columns, else the last
// candidate truncated. With no limit (cols 0) it returns the first.
func fit(cols int, candidates ...string) string {
	for _, c := range candidates {
		if cols <= 0 || len([]rune(c)) <= cols {
			return c
		}
	}
	return truncate(candidates[len(candidates)-1], cols)
}

func otherMessage(f *aws.Failure, cols int) string {
	var msg string
	var apiErr smithy.APIError
	if errors.As(f.Err, &apiErr) {
		msg = apiErr.ErrorMessage()
		if msg == "" {
			msg = apiErr.ErrorCode()
		}
	}
	if msg != "" {
		if verb := aws.OpVerb(f.Op); verb != "" {
			msg = verb + " failed: " + msg
		}
	} else if f.Err != nil {
		msg = f.Err.Error()
	}
	msg = strings.TrimSpace(scrub(msg))
	if msg == "" {
		msg = "AWS request failed."
	}
	return truncate(msg, cols)
}

// truncate shortens s to cols columns, preferring a word boundary. With no
// limit (cols 0) it returns s.
func truncate(s string, cols int) string {
	r := []rune(s)
	if cols <= 0 || len(r) <= cols {
		return s
	}
	cut := string(r[:cols-3])
	if i := strings.LastIndex(cut, " "); i > cols/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,;:") + "..."
}
