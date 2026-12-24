package rlarkctl

import (
	"cmp"
	"encoding/csv"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/pkg/logquery"
	"github.com/spf13/cobra"
)

// jobLogs prints a Job's logs: the stored ones of a time range, or where no log store answers, its Pods' own.
func (o *options) jobLogs(operation) *cobra.Command {
	var task, pod, query, from, to string
	var since time.Duration
	var follow, asCSV bool
	cmd := &cobra.Command{
		Use: "logs <name>", Short: "A Job's logs, oldest first", Args: cobra.ExactArgs(1),
		RunE: o.api(func(cmd *cobra.Command, c *client, args []string) error {
			parameters := url.Values{"order": {"asc"}, "limit": {"1000"}}
			for key, value := range map[string]string{"task": task, "pod": pod, "query": query, "to": to} {
				if value != "" {
					parameters.Set(key, value)
				}
			}
			parameters.Set("from", cmp.Or(from, time.Now().Add(-since).UTC().Format(time.RFC3339)))
			return newLogPrinter(cmd, asCSV).print(c, jobPath(args[0])+"/logs", parameters, follow)
		}),
	}
	flags := cmd.Flags()
	flags.StringVar(&task, "task", "", "Only this Task's (<job>-<role>)")
	flags.StringVar(&pod, "pod", "", "Only this worker's")
	flags.StringVar(&query, "query", "", "Only lines the log store finds by this query")
	flags.DurationVar(&since, "since", 15*time.Minute, "From this long ago")
	flags.StringVar(&from, "from", "", "From this time (RFC 3339), instead of --since")
	flags.StringVar(&to, "to", "", "Until this time (RFC 3339)")
	flags.BoolVar(&follow, "follow", false, "Go on with new lines until interrupted")
	flags.BoolVar(&asCSV, "csv", false, "As the console's export: timestamp, worker, role, message")
	return cmd
}

// logPrinter prints each line once, however often it is read.
type logPrinter struct {
	cmd    *cobra.Command
	stored storedEntries
	pods   podLogs
	csv    *csv.Writer
	asCSV  bool
}

func newLogPrinter(cmd *cobra.Command, asCSV bool) *logPrinter {
	return &logPrinter{cmd: cmd, stored: storedEntries{}, pods: podLogs{}, csv: csv.NewWriter(cmd.OutOrStdout()), asCSV: asCSV}
}

// logPage is an answer with a Job's logs: the stored entries, or the Pods' own logs.
type logPage struct {
	logquery.Result
	Pods []podLog `json:"pods"`
}

// print prints the log, and with follow goes on until interrupted.
func (p *logPrinter) print(c *client, path string, parameters url.Values, follow bool) error {
	if p.asCSV {
		_ = p.csv.Write([]string{"timestamp", "worker", "role", "message"})
	}
	for {
		from, err := p.read(c, path, parameters)
		if err != nil || !follow {
			return err
		}
		parameters.Set("from", from)
		select {
		case <-p.cmd.Context().Done():
			return nil
		case <-time.After(pollInterval):
		}
	}
}

// read prints every page from parameters' from on, and returns where the next read begins: shortly before the last
// entry, since lines reach the log store late.
func (p *logPrinter) read(c *client, path string, parameters url.Values) (from string, err error) {
	defer p.csv.Flush()
	query := maps.Clone(parameters)
	found := storedEntries{}
	var last time.Time
	for {
		page, err := read[logPage](p.cmd.Context(), c, withQuery(path, query))
		if err != nil {
			return "", err
		}
		for _, pod := range page.Pods {
			p.podLines(pod, p.pods.fresh(pod))
		}
		for _, entry := range page.Entries {
			if p.stored.isFresh(entry, found) {
				p.line(entry.Timestamp.Format(time.RFC3339Nano), entry.Labels["pod"], entry.Labels["task"], entry.Line)
			}
			if entry.Timestamp.After(last) {
				last = entry.Timestamp
			}
		}
		if page.NextCursor == "" {
			break
		}
		query.Set("cursor", page.NextCursor)
	}
	from = parameters.Get("from")
	began, _ := time.Parse(time.RFC3339, from)
	if next := last.Add(-30 * time.Second); next.After(began) {
		from = next.UTC().Format(time.RFC3339)
	}
	return from, nil
}

func (p *logPrinter) podLines(pod podLog, text string) {
	for line := range strings.SplitSeq(text, "\n") {
		if line != "" {
			p.line("", pod.Name, pod.Task, line)
		}
	}
}

func (p *logPrinter) line(timestamp, worker, role, message string) {
	if p.asCSV {
		_ = p.csv.Write([]string{timestamp, worker, role, message})
		return
	}
	fmt.Fprintln(p.cmd.OutOrStdout(), strings.TrimLeft(timestamp+" ["+worker+"] "+strings.TrimRight(message, "\n"), " "))
}

// storedEntries counts the entries of one time, worker and text, which may repeat.
type storedEntries map[storedEntry]int

type storedEntry struct{ timestamp, pod, line string }

// isFresh counts an entry in found, those of this read, and says whether an earlier read did not have that many.
func (e storedEntries) isFresh(entry logquery.Entry, found storedEntries) bool {
	key := storedEntry{entry.Timestamp.Format(time.RFC3339Nano), entry.Labels["pod"], entry.Line}
	found[key]++
	if found[key] <= e[key] {
		return false
	}
	e[key] = found[key]
	return true
}

type podLog struct {
	Name string `json:"podName"`
	Task string `json:"taskName"`
	Logs string `json:"logs"`
}

// podLogs has what was last printed of each Pod, by its name.
type podLogs map[string]printedPod

// printedPod is what was printed of a Pod: its own log, and what the Gateway said in place of a later one.
type printedPod struct{ log, notice string }

// podNotice is what the Gateway puts in place of a Pod's log that it cannot read.
var podNotice = regexp.MustCompile(`^(error fetching logs: |pod is \S*, no logs available$)`)

// fresh is what was not printed yet of a Pod's log. A notice is printed once, and the log printed before it still counts.
func (p podLogs) fresh(pod podLog) string {
	printed := p[pod.Name]
	if !podNotice.MatchString(pod.Logs) {
		p[pod.Name] = printedPod{log: pod.Logs}
		return freshLog(printed.log, pod.Logs)
	}
	p[pod.Name] = printedPod{log: printed.log, notice: pod.Logs}
	if pod.Logs == printed.notice {
		return ""
	}
	return pod.Logs
}

// freshLog is what log has after printed. Both are the Pod's latest lines, so log begins with the end of printed: the
// longest such end counts, since a log may repeat one line many times.
func freshLog(printed, log string) string {
	for end := printed; end != ""; {
		if fresh, ok := strings.CutPrefix(log, end); ok {
			return fresh
		}
		_, end, _ = strings.Cut(end, "\n")
	}
	return log
}
