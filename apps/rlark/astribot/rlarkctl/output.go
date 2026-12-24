package rlarkctl

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"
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

// listFields are where the API's lists keep their rows.
var listFields = []string{"items", "data", "users", "sessions", "events", "clusters", "machines", "nodes", "objects", "values", "sections"}

// items are the rows of a list: the answer itself, or what is under one of listFields. A storage listing's folders are
// rows too, and storage classes come as a map by name.
func items(answer any) ([]any, bool) {
	if rows, ok := answer.([]any); ok {
		return rows, true
	}
	object, _ := answer.(map[string]any)
	for _, field := range listFields {
		rows, ok := object[field].([]any)
		if !ok {
			continue
		}
		folders, _ := object["common_prefixes"].([]any)
		for _, folder := range folders {
			rows = append(rows, map[string]any{"key": folder})
		}
		return rows, true
	}
	byName, ok := object["data"].(map[string]any)
	if !ok {
		return nil, false
	}
	var rows []any
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		row, ok := byName[name].(map[string]any)
		if !ok {
			return nil, false
		}
		row["name"] = name
		rows = append(rows, row)
	}
	return rows, true
}

// setItems puts all the pages' rows into the first page, which is then the whole list.
func setItems(answer any, rows []any) {
	object := answer.(map[string]any)
	for _, field := range listFields {
		if _, ok := object[field].([]any); ok {
			object[field] = rows
			delete(object, "common_prefixes")
			return
		}
	}
}

// spaced: a path or a value that begins or ends with a space, which no row has and != would take for all of them.
var spaced = regexp.MustCompile(`^\s|\s$|^[^=!~]*(\s[=!~]|(=|!=|~)\s)`)

// matches says whether a row is selected: every one of path=value, path!=value, path~part.
func matches(row any, selects []string) (bool, error) {
	for _, s := range selects {
		i := strings.IndexAny(s, "=!~")
		if i <= 0 || s[i] == '!' && !strings.HasPrefix(s[i:], "!=") || s[i:] == "~" || spaced.MatchString(s) {
			return false, fmt.Errorf("--select %q is not <path>=<value>, <path>!=<value> or <path>~<part>, without spaces around them", s)
		}
		is := text(row, s[:i])
		var ok bool
		switch {
		case s[i] == '!':
			ok = is != s[i+2:]
		case s[i] == '=':
			ok = is == s[i+1:]
		default:
			ok = strings.Contains(is, s[i+1:])
		}
		if !ok {
			return false, nil
		}
	}
	return true, nil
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

// selected are the rows --select keeps.
func selected(rows []any, selects []string) ([]any, error) {
	var kept []any
	for _, row := range rows {
		ok, err := matches(row, selects)
		if err != nil {
			return nil, err
		}
		if ok {
			kept = append(kept, row)
		}
	}
	return kept, nil
}

// table prints rows by columns ("NAME=path …"); without columns, by the plain fields of the first row.
func table(w io.Writer, rows []any, columns string) {
	if columns == "" && len(rows) > 0 {
		if object, ok := rows[0].(map[string]any); ok {
			for _, field := range slices.Sorted(maps.Keys(object)) {
				switch object[field].(type) {
				case map[string]any, []any:
				default:
					columns += " " + strings.ToUpper(field) + "=" + field
				}
			}
		}
	}
	tab := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	defer tab.Flush()
	var paths []string
	for _, column := range strings.Fields(columns) {
		name, path, _ := strings.Cut(column, "=")
		paths = append(paths, path)
		fmt.Fprint(tab, name, "\t")
	}
	if len(paths) == 0 {
		paths = []string{""}
	} else {
		fmt.Fprintln(tab)
	}
	for _, row := range rows {
		for _, path := range paths {
			cell := strings.Join(strings.Fields(text(row, path)), " ")
			fmt.Fprint(tab, cmp.Or(cell, "-"), "\t")
		}
		fmt.Fprintln(tab)
	}
}

// printValue prints a value as it came: text as text, the rest as JSON or YAML.
func printValue(w io.Writer, value any, format string) error {
	if s, ok := value.(string); ok {
		_, err := fmt.Fprintln(w, strings.TrimRight(s, "\n"))
		return err
	}
	if value == nil {
		return nil
	}
	data, err := json.MarshalIndent(value, "", "  ")
	if err == nil && format == "yaml" {
		data, err = yaml.JSONToYAML(data)
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, strings.TrimRight(string(data), "\n"))
	return err
}

// answerRoom is more than any answer with a secret takes.
const answerRoom = 64 << 10

// writeOut writes what get gets to a new file only its owner reads, or with - or no --out to the output. The file is
// made before the request, and with once, of an answer that is not given again, so is the room for it: what cannot be
// kept is not asked for.
func writeOut(cmd *cobra.Command, out string, once bool, get func() (io.ReadCloser, error)) error {
	if out == "" && cmd.Flags().Changed("out") {
		return errors.New("--out names no file (-: the terminal)")
	}
	if out == "" || out == "-" {
		from, err := get()
		if err != nil {
			return err
		}
		defer from.Close()
		_, err = io.Copy(cmd.OutOrStdout(), from)
		return err
	}
	file, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	var from io.ReadCloser
	if once {
		_, err = file.Write(make([]byte, answerRoom))
		_, atStart := file.Seek(0, io.SeekStart)
		err = errors.Join(err, file.Sync(), atStart)
	}
	if err == nil {
		from, err = get()
	}
	if err != nil {
		return errors.Join(err, file.Close(), os.Remove(out))
	}
	defer from.Close()
	written, err := io.Copy(file, from)
	if once {
		err = errors.Join(err, file.Truncate(written))
	}
	return errors.Join(err, file.Close())
}
