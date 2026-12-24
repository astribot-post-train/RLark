// Package authorization evaluates Astribot IAM page and API policy.
package authorization

import (
	_ "embed"
	"encoding/csv"
	"net/url"
	"path"
	"slices"
	"strings"
)

//go:embed policy.csv
var policyData string

var policy = loadPolicy()

// rule is one row of the policy: whether roles may use methods on the addresses a path pattern matches.
// Roles and methods are words separated by spaces; the method * is any.
type rule struct {
	scope, roles, methods, path, effect string
}

func loadPolicy() []rule {
	rows, err := csv.NewReader(strings.NewReader(policyData)).ReadAll()
	if err != nil {
		panic("parse Astribot authorization policy: " + err.Error())
	}
	rules := make([]rule, 0, len(rows))
	for _, row := range rows {
		if len(row) != 5 {
			panic("invalid Astribot authorization policy row")
		}
		r := rule{scope: row[0], roles: row[1], methods: row[2], path: row[3], effect: row[4]}
		if !r.valid() {
			panic("invalid Astribot authorization policy row")
		}
		if slices.Contains(rules, r) {
			panic("duplicate Astribot authorization policy row")
		}
		rules = append(rules, r)
	}
	return rules
}

func (r rule) valid() bool {
	return (r.scope == "api" || r.scope == "page") && r.roles != "" && r.methods != "" &&
		strings.HasPrefix(r.path, "/") && (r.effect == "allow" || r.effect == "deny")
}

func (r rule) matches(scope, role, method, address string) bool {
	return r.scope == scope && containsWord(role, r.roles) &&
		(r.methods == "*" || containsWord(method, r.methods)) && matchesPath(address, r.path)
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

// evaluate allows a request when a rule allows it and no matching rule denies it.
func evaluate(scope, role, method, address string) bool {
	allowed := false
	for _, r := range policy {
		if !r.matches(scope, role, method, address) {
			continue
		}
		if r.effect == "deny" {
			return false
		}
		allowed = true
	}
	return allowed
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
