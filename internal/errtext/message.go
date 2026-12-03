package errtext

import (
	"errors"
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
	f := aws.Explain(err)
	if f == nil {
		return ""
	}
	switch f.Kind {
	case aws.KindDenied:
		return deniedMessage(f)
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
	return otherMessage(f)
}

func deniedMessage(f *aws.Failure) string {
	verb := aws.OpVerb(f.Op)
	if verb == "" {
		verb = "Action"
	}
	if f.Reason == aws.ReasonBlockPublicAccess {
		return fit(verb+" not permitted: Block Public Access prevents it.",
			"Not permitted: Block Public Access prevents it.")
	}
	if f.Action == "" {
		return verb + " not permitted with these credentials."
	}
	return fit(
		verb+" not permitted: these credentials lack "+f.Action+".",
		verb+" not permitted: credentials lack "+f.Action+".",
		verb+" not permitted: needs "+f.Action+".",
		"Not permitted: these credentials lack "+f.Action+".",
		"Not permitted: missing "+f.Action+".",
	)
}

// fit returns the first candidate within the column limit, else the last
// candidate truncated.
func fit(candidates ...string) string {
	for _, c := range candidates {
		if len([]rune(c)) <= maxMessageCols {
			return c
		}
	}
	return truncate(candidates[len(candidates)-1])
}

func otherMessage(f *aws.Failure) string {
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
	return truncate(msg)
}

// truncate shortens s to the column limit, preferring a word boundary.
func truncate(s string) string {
	r := []rune(s)
	if len(r) <= maxMessageCols {
		return s
	}
	cut := string(r[:maxMessageCols-3])
	if i := strings.LastIndex(cut, " "); i > maxMessageCols/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,;:") + "..."
}
