package aws

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"
)

// Pure helpers for reading IAM and bucket policy documents. Policy values
// are kept as raw JSON so unknown fields survive a rewrite.

// statementFields decodes one statement into its fields, or nil.
func statementFields(raw json.RawMessage) map[string]json.RawMessage {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields)
	return fields
}

// jsonText is the string value of raw, or "" when it is not a string.
func jsonText(raw json.RawMessage) string {
	s, _ := jsonString(raw)
	return s
}

// extraKeys names the statement keys not in allowed, such as Condition,
// NotAction, NotResource, Principal or NotPrincipal, in sorted order.
func extraKeys(fields map[string]json.RawMessage, allowed ...string) string {
	var extra []string
	for _, key := range sortedKeys(fields) {
		if !slices.Contains(allowed, key) {
			extra = append(extra, key)
		}
	}
	return strings.Join(extra, ", ")
}

// containsString reports whether raw, one string or a list of strings,
// holds value.
func containsString(raw json.RawMessage, value string) bool {
	values, ok := jsonStrings(raw)
	return ok && slices.Contains(values, value)
}

func sortedKeys(m map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func jsonString(raw json.RawMessage) (string, bool) {
	var s string
	if raw == nil || json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

// jsonStrings reads a policy value that is one string or a non-empty list of
// strings.
func jsonStrings(raw json.RawMessage) ([]string, bool) {
	if s, ok := jsonString(raw); ok {
		return []string{s}, true
	}
	var list []string
	if raw == nil || json.Unmarshal(raw, &list) != nil || len(list) == 0 {
		return nil, false
	}
	return list, true
}

func sortedUnique(values []string) []string {
	out := slices.Clone(values)
	sort.Strings(out)
	return slices.Compact(out)
}
