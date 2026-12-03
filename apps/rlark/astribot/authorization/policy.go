// Package authorization evaluates Astribot IAM page and API policy.
package authorization

import (
	_ "embed"
	"encoding/csv"
	"net/url"
	"path"
	"strings"
)

//go:embed policy.csv
var policyData string

var evaluate = compilePolicy(loadPolicy())

func loadPolicy() [][]string {
	policies, err := csv.NewReader(strings.NewReader(policyData)).ReadAll()
	if err != nil {
		panic("parse Astribot authorization policy: " + err.Error())
	}
	for _, policy := range policies {
		if len(policy) != 5 || (policy[0] != "api" && policy[0] != "page") ||
			policy[1] == "" || policy[2] == "" || !strings.HasPrefix(policy[3], "/") ||
			(policy[4] != "allow" && policy[4] != "deny") {
			panic("invalid Astribot authorization policy row")
		}
	}
	return policies
}

// APIPath normalizes an API request once before matching or signing it.
func APIPath(raw string) (string, bool) {
	raw, _, _ = strings.Cut(raw, "?")
	lower := strings.ToLower(raw)
	for _, escape := range []string{"%2e", "%2f", "%5c", "%25"} {
		if strings.Contains(lower, escape) {
			return "", false
		}
	}
	decoded, err := url.PathUnescape(raw)
	if err != nil || !strings.HasPrefix(decoded, "/api/v1/") ||
		strings.ContainsAny(decoded, "\\?#") || decoded != path.Clean(decoded) {
		return "", false
	}
	return decoded, true
}

// AllowsAPI decides access for a role, method and original API request URI.
func AllowsAPI(role, method, raw string) bool {
	decoded, ok := APIPath(raw)
	if !ok {
		return false
	}
	// The workbench can load TensorBoard assets but must not treat its subpaths
	// as normal resource identifiers or accept writes through its proxy.
	if (role == "operator" || role == "viewer") && strings.Contains(decoded, "/tensorboard") &&
		!matchesPath(decoded, "/api/v1/rlinf.io/v1alpha1/tasks/:name/tensorboard/:asset/**") {
		return false
	}
	return evaluate("api", role, method, decoded)
}

// AllowsPage checks a console route. Robot operators require the exact path.
func AllowsPage(role, method, decoded string) bool {
	clean := path.Clean("/" + strings.TrimLeft(decoded, "/"))
	if role == RobotOperatorRole {
		if decoded != clean || strings.ContainsAny(decoded, "\\?#") {
			return false
		}
	} else {
		clean = strings.ToLower(clean)
	}
	return evaluate("page", role, method, clean)
}

func containsWord(value, choices string) bool {
	for choice := range strings.FieldsSeq(choices) {
		if value == choice {
			return true
		}
	}
	return false
}

// matchesPath uses literal segments, one-segment parameters and an optional
// trailing ** for a subtree. Callers supply canonical paths.
func matchesPath(address, pattern string) bool {
	segments := strings.Split(strings.TrimPrefix(address, "/"), "/")
	expected := strings.Split(strings.TrimPrefix(pattern, "/"), "/")
	for index, segment := range expected {
		if segment == "**" {
			return true
		}
		if index >= len(segments) {
			return false
		}
		if strings.HasPrefix(segment, ":") {
			if segments[index] == "" {
				return false
			}
		} else if segment != segments[index] {
			return false
		}
	}
	return len(segments) == len(expected)
}
