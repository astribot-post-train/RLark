package rlarkctl

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

func (o *options) selectFlag(cmd *cobra.Command) {
	cmd.Flags().StringArrayVar(&o.selects, "select", nil, "Only those of the group's list where <path>=<value>, <path>!=<value> or <path>~<part> (repeatable, all hold)")
}

// selector is one --select: the rows whose text at path is value (=), is not (!=) or has it as a part (~).
type selector struct{ path, operator, value string }

var (
	selectorForm = regexp.MustCompile(`(?s)^([^=!~]+)(=|!=|~)(.*)$`)
	// A path or a value that begins or ends with a space is in no row, and != would take it for all of them.
	spaced = regexp.MustCompile(`^\s|\s$`)
)

func parseSelectors(given []string) ([]selector, error) {
	var selectors []selector
	for _, one := range given {
		found := selectorForm.FindStringSubmatch(one)
		if found == nil || found[2] == "~" && found[3] == "" || spaced.MatchString(found[1]) || spaced.MatchString(found[3]) {
			return nil, fmt.Errorf("--select %q is not <path>=<value>, <path>!=<value> or <path>~<part>, without spaces around them", one)
		}
		selectors = append(selectors, selector{path: found[1], operator: found[2], value: found[3]})
	}
	return selectors, nil
}

func (s selector) String() string { return s.path + s.operator + s.value }

func (s selector) matches(row any) bool {
	is := text(row, s.path)
	switch s.operator {
	case "=":
		return is == s.value
	case "!=":
		return is != s.value
	}
	return strings.Contains(is, s.value)
}

// selected are the rows that every selector matches.
func selected(rows []any, selectors []selector) []any {
	var kept []any
	for _, row := range rows {
		if !slices.ContainsFunc(selectors, func(s selector) bool { return !s.matches(row) }) {
			kept = append(kept, row)
		}
	}
	return kept
}

// knownPaths refuses a mistyped path, which is in no row: != would act on all of them. A column of the list may be empty
// in all.
func knownPaths(selectors []selector, columns []string, listed []any) error {
	for _, s := range selectors {
		isColumn := slices.ContainsFunc(columns, func(column string) bool { return strings.HasSuffix(column, "="+s.path) })
		if !isColumn && !slices.ContainsFunc(listed, func(row any) bool { return lookup(row, s.path) != nil }) {
			return fmt.Errorf("--select %q: nothing listed has %s", s, s.path)
		}
	}
	return nil
}
