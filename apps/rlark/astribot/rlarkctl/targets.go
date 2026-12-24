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

func (o *options) selectFlag(cmd *cobra.Command) {
	cmd.Flags().StringArrayVar(&o.selects, "select", nil, "Only those of the group's list where <path>=<value>, <path>!=<value> or <path>~<part> (repeatable, all hold)")
}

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
	rows, listed, err := o.rows(ctx, c, list, query)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, errors.New("--select selects nothing")
	}
	columns := strings.Fields(list.columns)
	if err := knownPaths(o.selects, columns, listed); err != nil {
		return nil, err
	}
	_, name, _ := strings.Cut(columns[0], "=")
	_, label, _ := strings.Cut(columns[1], "=")
	for _, row := range rows {
		targets = append(targets, picked{text(row, name), text(row, "metadata.namespace"), strings.TrimSpace(text(row, name) + " " + text(row, label))})
	}
	return targets, nil
}

// knownPaths refuses a mistyped path, which is in no row: != would act on all of them. A column of the list may be empty
// in all.
func knownPaths(selects, columns []string, listed []any) error {
	for _, s := range selects {
		path := s[:strings.IndexAny(s, "=!~")]
		isColumn := slices.ContainsFunc(columns, func(column string) bool { return strings.HasSuffix(column, "="+path) })
		if !isColumn && !slices.ContainsFunc(listed, func(row any) bool { return lookup(row, path) != nil }) {
			return fmt.Errorf("--select %q: nothing listed has %s", s, path)
		}
	}
	return nil
}

// rows are those --select selects, and all of the list.
func (o *options) rows(ctx context.Context, c *client, list operation, query url.Values) (kept, listed []any, err error) {
	answer, err := c.list(ctx, list.path, query)
	if err != nil {
		return nil, nil, err
	}
	listed, _ = items(answer)
	if list.only != "" {
		listed = slices.DeleteFunc(slices.Clone(listed), func(row any) bool { return text(row, list.only) == "" })
	}
	kept, err = selected(listed, o.selects)
	return kept, listed, err
}

// shown are the targets as they are asked about, a line each.
func shown(targets []picked) string {
	lines := ""
	for _, target := range targets {
		lines += "\n  " + target.shown
	}
	return lines
}

// clusterNamespace is the management namespace of a cluster's Nodes.
func (c *client) clusterNamespace(ctx context.Context, cluster string) (string, error) {
	rows, err := c.rows(ctx, "/api/v1/clusters")
	if err != nil {
		return "", err
	}
	rows = where(rows, map[string]string{"id": cluster})
	if len(rows) != 1 || text(rows[0], "agentNamespace") == "" {
		return "", fmt.Errorf("there is no cluster %s with Nodes", cluster)
	}
	return text(rows[0], "agentNamespace"), nil
}

// place is the Node a command names: the query's @namespace, @cluster and @uid. The namespace or the cluster, if one is
// given, says which Node of several of the name.
func (c *client) place(ctx context.Context, name, namespace, cluster string) (map[string]string, error) {
	rows, err := c.rows(ctx, nodes)
	if err != nil {
		return nil, err
	}
	if namespace == "" && cluster != "" {
		if namespace, err = c.clusterNamespace(ctx, cluster); err != nil {
			return nil, err
		}
	}
	node, err := nodeNamed(rows, name, namespace)
	if err != nil {
		return nil, err
	}
	namespace = text(node, "metadata.namespace")
	clusters, err := c.rows(ctx, "/api/v1/clusters")
	if err != nil {
		return nil, err
	}
	place := map[string]string{"@namespace": namespace, "@uid": text(node, "status.kubernetesNodeUID")}
	for _, row := range where(clusters, map[string]string{"agentNamespace": namespace}) {
		place["@cluster"] = text(row, "id")
	}
	return place, nil
}

// nodeNamed is the Node of a name in a list of them, in the namespace given or whichever it is in.
func nodeNamed(rows []any, name, namespace string) (any, error) {
	fields := map[string]string{"metadata.name": name}
	if namespace != "" {
		fields["metadata.namespace"] = namespace
	}
	rows = where(rows, fields)
	if len(rows) != 1 {
		var namespaces []string
		for _, row := range rows {
			namespaces = append(namespaces, text(row, "metadata.namespace"))
		}
		return nil, fmt.Errorf("%d Nodes are named %s %v: give --namespace or --cluster-id, whichever the command has", len(rows), name, namespaces)
	}
	return rows[0], nil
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
