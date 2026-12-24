package rlarkctl

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
)

var placeholder = regexp.MustCompile(`\{([^}]+)\}`)

// address is the operation's path with its arguments in it; a {name...} takes one with its slashes.
func (op operation) address(args []string) string {
	return placeholder.ReplaceAllStringFunc(op.path, func(hole string) string {
		name, whole := strings.CutSuffix(strings.Trim(hole, "{}"), "...")
		value := args[slices.Index(op.arguments.names, name)]
		if whole {
			return escapeSegments(value)
		}
		return url.PathEscape(value)
	})
}

// escapeSegments escapes a path but keeps its slashes, which the console's proxy wants as they are.
func escapeSegments(path string) string {
	segments := strings.Split(path, "/")
	for i, segment := range segments {
		segments[i] = url.PathEscape(segment)
	}
	return strings.Join(segments, "/")
}

// withQuery adds the values as the address's query. The console's sign-in service refuses an address that has %2F in it
// or ends with a slash, so slashes stay unescaped and an & follows a last one.
func withQuery(address string, values url.Values) string {
	encoded := strings.ReplaceAll(values.Encode(), "%2F", "/")
	if encoded == "" {
		return address
	}
	if strings.HasSuffix(encoded, "/") {
		encoded += "&"
	}
	return address + "?" + encoded
}
