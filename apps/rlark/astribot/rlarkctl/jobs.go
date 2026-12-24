package rlarkctl

import (
	"cmp"
	"encoding/csv"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

func jobPath(name string) string { return crds + "jobs/" + url.PathEscape(name) }

// jobWait waits for Jobs to reach a phase.
func (o *options) jobWait(list operation) *cobra.Command {
	var until, fail []string
	var timeout time.Duration
	cmd := &cobra.Command{
		Use: "wait <name...>", Short: "Wait until Jobs reach a phase",
		Long: "Wait until Jobs reach a phase; one they are in already ends it at once. What was just asked of a Job is waited for with\n--wait of job create, start, stop and restart.",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			targets, err := o.pick(cmd.Context(), c, list, nil, args)
			if err != nil {
				return err
			}
			return inTurn(targets, func(target picked) error {
				return c.follow(cmd, waitFor{field: "status.phase", done: until, failed: fail}, jobPath(target.name), nil, timeout)
			})
		},
	}
	o.selectFlag(cmd)
	cmd.Flags().StringSliceVar(&until, "until", []string{"Running", "Succeeded"}, "The phases that end the wait")
	cmd.Flags().StringSliceVar(&fail, "fail", []string{"Failed"}, "The phases that fail it")
	cmd.Flags().DurationVar(&timeout, "timeout", 30*time.Minute, "How long to wait for each")
	return cmd
}

// jobCleanStart is the console's start of a failed Job: stop it, wait until none of its workers is left, start it.
func (o *options) jobCleanStart(list operation) *cobra.Command {
	var timeout time.Duration
	cmd := &cobra.Command{
		Use: "clean-start <name...>", Short: "Stop Jobs, wait until no worker is left, and start them (a failed Job's start)",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, err := o.client()
			if err != nil {
				return err
			}
			targets, err := o.pick(ctx, c, list, nil, args)
			if err != nil {
				return err
			}
			if err := o.confirm(cmd, "Stop and start:"+shown(targets)+"\nTheir workers end."); err != nil {
				return err
			}
			return inTurn(targets, func(target picked) error {
				name := target.name
				stopped, err := c.call(ctx, http.MethodPatch, jobPath(name), decode([]byte(`{"spec":{"suspended":true}}`)))
				if err != nil {
					return err
				}
				err = poll(ctx, timeout, func() (bool, error) {
					job, err := c.call(ctx, http.MethodGet, jobPath(name), nil)
					if err != nil {
						return false, unlessRetryable(err)
					}
					tasks, _ := lookup(job, "status.tasks").([]any)
					running, _ := selected(tasks, []string{"phase=Running"})
					return text(job, "status.phase") == "Stopped" && len(running) == 0 &&
						number(job, "status.observedGeneration") >= number(stopped, "metadata.generation"), nil
				})
				if err != nil {
					return fmt.Errorf("stopped and not started: %w", err)
				}
				if _, err := c.call(ctx, http.MethodPost, jobPath(name)+"/start", nil); err != nil {
					return fmt.Errorf("stopped and not started: %w", err)
				}
				fmt.Fprintln(cmd.OutOrStdout(), "started", name)
				return nil
			})
		},
	}
	o.selectFlag(cmd)
	cmd.Flags().DurationVar(&timeout, "timeout", 2*time.Minute, "How long to wait for a Job's workers to end")
	return cmd
}

// jobLogs prints a Job's logs: the stored ones of a time range, or where no log store answers, its Pods' own.
func (o *options) jobLogs() *cobra.Command {
	var task, pod, query, from, to string
	var since time.Duration
	var follow, asCSV bool
	cmd := &cobra.Command{
		Use: "logs <name>", Short: "A Job's logs, oldest first", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			parameters := url.Values{"order": {"asc"}, "limit": {"1000"}}
			for key, value := range map[string]string{"task": task, "pod": pod, "query": query, "to": to} {
				if value != "" {
					parameters.Set(key, value)
				}
			}
			parameters.Set("from", cmp.Or(from, time.Now().Add(-since).UTC().Format(time.RFC3339)))
			printer := newLogPrinter(cmd, asCSV)
			if asCSV {
				_ = printer.csv.Write([]string{"timestamp", "worker", "role", "message"})
			}
			for {
				if err := printer.read(c, jobPath(args[0])+"/logs", parameters); err != nil {
					return err
				}
				if !follow {
					return nil
				}
				select {
				case <-cmd.Context().Done():
					return nil
				case <-time.After(pollInterval):
				}
			}
		},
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
	return &logPrinter{cmd: cmd, told: map[string]int{}, pods: map[string]string{}, notices: map[string]string{}, csv: csv.NewWriter(cmd.OutOrStdout()), asCSV: asCSV}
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

// read prints every page from parameters' from on, and moves from forward to shortly before the last entry: lines
// reach the log store late, and told leaves out what an earlier read printed.
func (p *logPrinter) read(c *client, path string, parameters url.Values) error {
	defer p.csv.Flush()
	defer parameters.Del("cursor")
	var last time.Time
	found := map[string]int{}
	for {
		answer, err := c.call(p.cmd.Context(), http.MethodGet, withQuery(path, parameters), nil)
		if err != nil {
			return err
		}
		pods, _ := lookup(answer, "pods").([]any)
		for _, pod := range pods {
			p.podLog(text(pod, "podName"), text(pod, "taskName"), text(pod, "logs"))
		}
		entries, _ := lookup(answer, "entries").([]any)
		for _, entry := range entries {
			timestamp, worker := text(entry, "timestamp"), text(entry, "labels.pod")
			key := timestamp + "\x00" + worker + "\x00" + text(entry, "line")
			if found[key]++; found[key] > p.told[key] {
				p.told[key] = found[key]
				p.line(timestamp, worker, text(entry, "labels.task"), text(entry, "line"))
			}
			if at, err := time.Parse(time.RFC3339, timestamp); err == nil && at.After(last) {
				last = at
			}
		}
		if text(answer, "hasMore") != "true" || text(answer, "nextCursor") == "" {
			from, _ := time.Parse(time.RFC3339, parameters.Get("from"))
			if next := last.Add(-30 * time.Second); next.After(from) {
				parameters.Set("from", next.UTC().Format(time.RFC3339))
			}
			return nil
		}
		parameters.Set("cursor", text(answer, "nextCursor"))
	}
}
