package rlarkctl

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"
)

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
	if once {
		err = reserve(file)
	}
	var from io.ReadCloser
	if err == nil {
		from, err = get()
	}
	if err != nil {
		return errors.Join(err, file.Close(), os.Remove(out))
	}
	defer from.Close()
	written, err := io.Copy(file, from)
	return errors.Join(err, file.Truncate(written), file.Close())
}

// reserve takes the room for an answer on the disk; what the answer leaves of it is cut off afterwards.
func reserve(file *os.File) error {
	_, err := file.Write(make([]byte, answerRoom))
	_, atStart := file.Seek(0, io.SeekStart)
	return errors.Join(err, file.Sync(), atStart)
}
