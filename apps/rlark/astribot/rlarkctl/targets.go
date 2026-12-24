package rlarkctl

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/spf13/cobra"
)

// picked is what a command acts on: shown is how it is asked about, namespace the one of the row --select found.
type picked struct{ name, namespace, shown string }

func (p picked) String() string { return p.name }

// pick takes the arguments, or with --select the rows of list it selects.
func (o *options) pick(ctx context.Context, c *client, list operation, query url.Values, args []string) ([]picked, error) {
	var targets []picked
	if len(o.selects) == 0 {
		if len(args) == 0 {
			return nil, errors.New("name what to act on, or --select it")
		}
		for _, arg := range args {
			targets = append(targets, picked{name: arg, shown: arg})
		}
		return targets, nil
	}
	if len(args) > 0 {
		return nil, errors.New("names or --select, not both")
	}
	selectors, err := parseSelectors(o.selects)
	if err != nil {
		return nil, err
	}
	listed, err := c.listed(ctx, list, query)
	if err != nil {
		return nil, err
	}
	rows := selected(listed, selectors)
	if len(rows) == 0 {
		return nil, errors.New("--select selects nothing")
	}
	columns := list.answer.columns
	if err := knownPaths(selectors, columns, listed); err != nil {
		return nil, err
	}
	for _, row := range rows {
		name, label := text(row, columns[0].path), text(row, columns[1].path)
		targets = append(targets, picked{name: name, namespace: text(row, "metadata.namespace"), shown: strings.TrimSpace(name + " " + label)})
	}
	return targets, nil
}

// listed are the rows of an operation's list, and of those with only the ones that have a value there.
func (c *client) listed(ctx context.Context, list operation, query url.Values) ([]any, error) {
	rows, err := c.pages(ctx, list.path, query, list.answer.rows)
	if only := list.answer.only; only != "" {
		rows = slices.DeleteFunc(rows, func(row any) bool { return text(row, only) == "" })
	}
	return rows, err
}

// agree picks what a command acts on and asks about it: the question, each target and what follows from it.
func (o *options) agree(cmd *cobra.Command, c *client, list operation, query url.Values, args []string, question, consequence string) ([]picked, error) {
	targets, err := o.pick(cmd.Context(), c, list, query, args)
	if err != nil {
		return nil, err
	}
	return targets, o.confirm(cmd, question+":"+shown(targets)+consequence)
}

// shown are the targets as they are asked about, a line each.
func shown(targets []picked) string {
	lines := ""
	for _, target := range targets {
		lines += "\n  " + target.shown
	}
	return lines
}

// inTurn does one thing for each of several, one after the other: the failures are named, and none keeps the others
// from being done.
func inTurn[T fmt.Stringer](targets []T, do func(T) error) error {
	var failed error
	for _, target := range targets {
		failed = errors.Join(failed, named(targets, target, do(target)))
	}
	return failed
}

// atOnce does one thing for each of several, all at once (a site's robots are set together): the failures are named,
// and none keeps the others from being done. What each prints goes out whole, not mixed with another's.
func atOnce[T fmt.Stringer](cmd *cobra.Command, targets []T, do func(T) error) error {
	if len(targets) > 1 {
		cmd.SetOut(&lockedWriter{to: cmd.OutOrStdout()})
		cmd.SetErr(&lockedWriter{to: cmd.ErrOrStderr()})
	}
	var group sync.WaitGroup
	failures := make([]error, len(targets))
	for i, target := range targets {
		group.Go(func() { failures[i] = named(targets, target, do(target)) })
	}
	group.Wait()
	return errors.Join(failures...)
}

// named says which target failed when there are several.
func named[T fmt.Stringer](targets []T, target T, err error) error {
	if err == nil || len(targets) == 1 {
		return err
	}
	return fmt.Errorf("%s: %w", target, err)
}

type lockedWriter struct {
	sync.Mutex
	to io.Writer
}

func (w *lockedWriter) Write(p []byte) (int, error) {
	w.Lock()
	defer w.Unlock()
	return w.to.Write(p)
}
