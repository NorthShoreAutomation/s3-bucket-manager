// Package confirm is the one rule for confirming an action, shared by the
// terminal interface and the command line. Actions come in three tiers:
//
//   - Review: actions that are safe or easy to undo (create, activate a key,
//     upload without overwriting) need only a review and Enter.
//   - TypeYes: actions that break access but can be reversed (deactivate a
//     key, remove a user's bucket access, make public or private, overwrite)
//     need "yes", in any case.
//   - TypeName: actions that can't be undone (delete a file, folder,
//     selection, bucket, user or access key) need the exact name, case and
//     all.
package confirm

import (
	"bufio"
	"fmt"
	"io"
	"strings"

	"github.com/dcorbell/s3m/internal/safetext"
)

// Tier is how strongly an action must be confirmed.
type Tier int

const (
	Review Tier = iota
	TypeYes
	TypeName
)

// Yes is the word TypeYes asks for.
const Yes = "yes"

// Matches reports whether typed confirms an action of the tier. For TypeName,
// want is the name: typed must equal it exactly, or equal the name as shown
// when it holds characters that are shown escaped. For TypeYes, typed is
// "yes" in any case, ignoring surrounding spaces. Review needs nothing typed.
func Matches(tier Tier, want, typed string) bool {
	switch tier {
	case Review:
		return true
	case TypeYes:
		return strings.EqualFold(strings.TrimSpace(typed), Yes)
	case TypeName:
		return want != "" && (typed == want || typed == safetext.Clean(want))
	}
	return false
}

// Word is what the user types for the tier, as shown: "yes", or the name.
func Word(tier Tier, want string) string {
	if tier == TypeYes {
		return Yes
	}
	return safetext.Clean(want)
}

// Prompt writes question and "Type <word> to confirm: " to out, reads one
// line from in and reports whether it confirms. A read error or end of input
// before a line is a refusal.
func Prompt(in io.Reader, out io.Writer, question string, tier Tier, want string) (bool, error) {
	if tier == Review {
		return true, nil
	}
	if _, err := fmt.Fprintf(out, "%s\nType %s to confirm: ", question, Word(tier, want)); err != nil {
		return false, err
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && line == "" {
		return false, nil
	}
	line = strings.TrimRight(line, "\r\n")
	return Matches(tier, want, line), nil
}
