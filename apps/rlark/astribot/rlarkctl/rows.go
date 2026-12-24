package rlarkctl

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// A path of an answer is metadata.name or metadata.labels[rlark.io/power-state].
var pathSegment = regexp.MustCompile(`\[[^\]]+\]|[^.\[]+`)

func segments(path string) []string {
	parts := pathSegment.FindAllString(path, -1)
	for i, part := range parts {
		parts[i] = strings.Trim(part, "[]")
	}
	return parts
}

func lookup(value any, path string) any {
	for _, segment := range segments(path) {
		object, ok := value.(map[string]any)
		if !ok {
			return nil
		}
		value = object[segment]
	}
	return value
}

// text is the value at path as a cell shows it; "" when there is none.
func text(value any, path string) string {
	switch at := lookup(value, path).(type) {
	case nil:
		return ""
	case []any:
		cells := make([]string, len(at))
		for i, cell := range at {
			cells[i] = text(cell, "")
		}
		return strings.Join(cells, ",")
	case map[string]any:
		data, _ := json.Marshal(at)
		return string(data)
	default:
		return fmt.Sprint(at)
	}
}

func number(value any, path string) int {
	n, _ := strconv.Atoi(text(value, path))
	return n
}

// where are the rows whose fields, by path, are what is given.
func where(rows []any, fields map[string]string) []any {
	var kept []any
	for _, row := range rows {
		if hasFields(row, fields) {
			kept = append(kept, row)
		}
	}
	return kept
}

func hasFields(row any, fields map[string]string) bool {
	for path, value := range fields {
		if text(row, path) != value {
			return false
		}
	}
	return true
}
