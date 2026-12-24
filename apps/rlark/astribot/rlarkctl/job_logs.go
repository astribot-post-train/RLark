package rlarkctl

import (
	"cmp"
	"encoding/csv"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// jobLogs prints a Job's logs: the stored ones of a time range, or where no log store answers, its Pods' own.
func (o *options) jobLogs() *cobra.Command {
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
			printer := newLogPrinter(cmd, asCSV)
			return printer.print(c, jobPath(args[0])+"/logs", parameters, follow)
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

// logPrinter prints what it has not printed: of the stored entries of one time, worker and text as many as told does not
// count yet, of a Pod's own log what follows its end. notices are what the Gateway last said in place of a Pod's log.
type logPrinter struct {
	cmd           *cobra.Command
	told          map[string]int
	pods, notices map[string]string
	csv           *csv.Writer
	asCSV         bool
}

func newLogPrinter(cmd *cobra.Command, asCSV bool) *logPrinter {
	return &logPrinter{
		cmd: cmd, told: map[string]int{}, pods: map[string]string{}, notices: map[string]string{},
		csv: csv.NewWriter(cmd.OutOrStdout()), asCSV: asCSV,
	}
}

// podNotice is what the Gateway puts in place of a Pod's log that it cannot read.
var podNotice = regexp.MustCompile(`^(error fetching logs: |pod is \S*, no logs available$)`)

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

// podLog prints what is new of a Pod's own log. A notice is printed once, and the log printed before it still counts.
func (p *logPrinter) podLog(name, task, log string) {
	fresh := freshLog(p.pods[name], log)
	if podNotice.MatchString(log) {
		if log == p.notices[name] {
			return
		}
		p.notices[name], fresh = log, log
	} else {
		p.pods[name] = log
		delete(p.notices, name)
	}
	for _, line := range strings.Split(strings.TrimRight(fresh, "\n"), "\n") {
		if line != "" {
			p.line("", name, task, line)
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

// logPage is an answer with a Job's logs: the stored entries, or the Pods' own logs.
type logPage struct {
	Pods []struct {
		Name string `json:"podName"`
		Task string `json:"taskName"`
		Logs string `json:"logs"`
	} `json:"pods"`
	Entries    []logEntry `json:"entries"`
	HasMore    bool       `json:"hasMore"`
	NextCursor string     `json:"nextCursor"`
}

type logEntry struct {
	Timestamp string `json:"timestamp"`
	Line      string `json:"line"`
	Labels    struct {
		Pod  string `json:"pod"`
		Task string `json:"task"`
	} `json:"labels"`
}

// print prints the log, and with follow goes on until interrupted.
func (p *logPrinter) print(c *client, path string, parameters url.Values, follow bool) error {
	if p.asCSV {
		_ = p.csv.Write([]string{"timestamp", "worker", "role", "message"})
	}
	for {
		if err := p.read(c, path, parameters); err != nil || !follow {
			return err
		}
		select {
		case <-p.cmd.Context().Done():
			return nil
		case <-time.After(pollInterval):
		}
	}
}

// read prints every page from parameters' from on, and moves from forward to shortly before the last entry: lines
// reach the log store late, and told leaves out what an earlier read printed.
func (p *logPrinter) read(c *client, path string, parameters url.Values) error {
	defer p.csv.Flush()
	defer parameters.Del("cursor")
	found := map[string]int{}
	var last time.Time
	for {
		page, err := read[logPage](p.cmd.Context(), c, withQuery(path, parameters))
		if err != nil {
			return err
		}
		for _, pod := range page.Pods {
			p.podLog(pod.Name, pod.Task, pod.Logs)
		}
		for _, entry := range page.Entries {
			if at := p.entry(entry, found); at.After(last) {
				last = at
			}
		}
		if !page.HasMore || page.NextCursor == "" {
			break
		}
		parameters.Set("cursor", page.NextCursor)
	}
	from, _ := time.Parse(time.RFC3339, parameters.Get("from"))
	if next := last.Add(-30 * time.Second); next.After(from) {
		parameters.Set("from", next.UTC().Format(time.RFC3339))
	}
	return nil
}

// entry prints a stored entry unless an earlier read did, and returns its time; found counts those of this read.
func (p *logPrinter) entry(entry logEntry, found map[string]int) time.Time {
	key := entry.Timestamp + "\x00" + entry.Labels.Pod + "\x00" + entry.Line
	if found[key]++; found[key] > p.told[key] {
		p.told[key] = found[key]
		p.line(entry.Timestamp, entry.Labels.Pod, entry.Labels.Task, entry.Line)
	}
	at, _ := time.Parse(time.RFC3339, entry.Timestamp)
	return at
}
