package rlarkctl

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"
)

// table prints rows by columns; without columns, by the plain fields of the first row.
func table(w io.Writer, rows []any, columns []column) {
	if len(columns) == 0 {
		columns = plainColumns(rows)
	}
	tab := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	defer tab.Flush()
	if len(columns) == 0 { // the rows are plain values
		columns = []column{{}}
	} else {
		for _, column := range columns {
			fmt.Fprint(tab, column.name, "\t")
		}
		fmt.Fprintln(tab)
	}
	for _, row := range rows {
		for _, column := range columns {
			cell := strings.Join(strings.Fields(text(row, column.path)), " ")
			fmt.Fprint(tab, cmp.Or(cell, "-"), "\t")
		}
		fmt.Fprintln(tab)
	}
}

// plainColumns are the fields of the first row that hold neither an object nor a list; none when it is no object.
func plainColumns(rows []any) []column {
	if len(rows) == 0 {
		return nil
	}
	first, _ := rows[0].(map[string]any)
	var columns []column
	for _, field := range slices.Sorted(maps.Keys(first)) {
		_, isObject := first[field].(map[string]any)
		_, isList := first[field].([]any)
		if !isObject && !isList {
			columns = append(columns, column{name: strings.ToUpper(field), path: field})
		}
	}
	return columns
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

func (o *options) printList(cmd *cobra.Command, c *client, address string, form answerForm, query url.Values) error {
	selectors, err := parseSelectors(o.selects)
	if err != nil {
		return err
	}
	listed, err := c.listed(cmd.Context(), address, form, query)
	if err != nil {
		return err
	}
	rows := selected(listed, selectors)
	if o.output != "table" {
		if rows == nil {
			rows = []any{}
		}
		return printValue(cmd.OutOrStdout(), rows, o.output)
	}
	table(cmd.OutOrStdout(), rows, form.columns)
	return nil
}

// printAnswer prints what was read, and of what was done the object's name and phase: -o json has the rest.
func (o *options) printAnswer(cmd *cobra.Command, op operation, answer any) error {
	if op.method == http.MethodGet || o.output != "table" {
		return printValue(cmd.OutOrStdout(), answer, o.output)
	}
	answer = objectOf(answer)
	if name := text(answer, "metadata.name"); name != "" {
		fmt.Fprintln(cmd.OutOrStdout(), strings.TrimSpace(op.short+": "+name+" "+text(answer, "status.phase")))
		return nil
	}
	if answer == nil {
		fmt.Fprintln(cmd.OutOrStdout(), op.short+": done")
		return nil
	}
	return printValue(cmd.OutOrStdout(), answer, o.output)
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
	file, err := newFile(out)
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

// newFile makes a file that only its owner reads. One that is there stays as it is, and is an error.
func newFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
}

// writeWhole has write fill the file. An interrupt ends it, and a file that did not come whole is removed.
func writeWhole(ctx context.Context, file *os.File, write func(context.Context) error) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := errors.Join(write(ctx), file.Close()); err != nil {
		return errors.Join(err, os.Remove(file.Name()))
	}
	return nil
}

// reserve takes the room for an answer on the disk; what the answer leaves of it is cut off afterwards.
func reserve(file *os.File) error {
	_, err := file.Write(make([]byte, answerRoom))
	_, atStart := file.Seek(0, io.SeekStart)
	return errors.Join(err, file.Sync(), atStart)
}
