package rlarkctl

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
)

// operationCommand is an operation as its command knows it: list is its group's, named are the arguments of its use, the
// last of which repeats when it takes many.
type operationCommand struct {
	operation
	*commandFlags
	list  operation
	named []string
	many  bool
}

// command is an operation as a cobra command; list is its group's.
func (o *options) command(op, list operation) *cobra.Command {
	_, use, _ := strings.Cut(op.use, " ")
	cmd := &cobra.Command{Use: use, Short: op.short, Long: op.short + ".\n\n" + op.method + " " + op.path}
	if op.unasked != "" {
		cmd.Long += "\nIt does not ask first: " + op.unasked + "."
	}
	named, many := argumentNames(op.use)
	switch {
	case many && len(named) == 1 && list.columns != "":
		o.selectFlag(cmd)
	case many, op.fill != nil:
		cmd.Args = cobra.MinimumNArgs(len(named))
	default:
		cmd.Args = cobra.ExactArgs(len(named))
	}
	if op.columns != "" {
		o.selectFlag(cmd)
	}
	oc := operationCommand{operation: op, commandFlags: defineFlags(cmd, op), list: list, named: named, many: many}
	cmd.RunE = o.api(func(cmd *cobra.Command, c *client, args []string) error { return o.perform(cmd, c, oc, args) })
	return cmd
}

// argumentNames are the <arg>s of a use, and whether the last one repeats (<arg...>).
func argumentNames(use string) (named []string, many bool) {
	for _, word := range strings.Fields(use)[2:] {
		if name, ok := strings.CutPrefix(word, "<"); ok {
			name, many = strings.CutSuffix(strings.TrimSuffix(name, ">"), "...")
			named = append(named, name)
		}
	}
	return named, many
}

// perform does an operation for every target of the command line, once it is agreed to.
func (o *options) perform(cmd *cobra.Command, c *client, oc operationCommand, args []string) error {
	var filling []string
	if oc.fill != nil {
		args, filling = args[:len(oc.named)], args[len(oc.named):]
	}
	body, err := oc.commandFlags.body(cmd, c, oc.operation, filling)
	if err != nil {
		return err
	}
	targets, fixed, err := o.targetsOf(cmd.Context(), c, oc, args)
	if err != nil {
		return err
	}
	in := invocation{operationCommand: oc, cmd: cmd, c: c, fixed: fixed, body: body}
	if own, ok := decode([]byte(oc.operation.body)).(map[string]any); ok {
		if field := disagreement(own, body, in.argumentsOf(targets[0])); field != "" {
			return fmt.Errorf("the body's %s is not what the command says", field)
		}
	}
	if oc.method != "GET" && oc.unasked == "" {
		if err := o.confirm(cmd, in.question(targets)); err != nil {
			return err
		}
	}
	do := func(target picked) error { return o.request(in, target) }
	if oc.together {
		return atOnce(cmd, targets, do)
	}
	return inTurn(targets, do)
}

// targetsOf splits the arguments into those fixed for every target and the targets: with <name...> the last
// arguments or the rows --select picks, otherwise one target. The list is asked for with what the two commands have in
// common, such as the cluster.
func (o *options) targetsOf(ctx context.Context, c *client, oc operationCommand, args []string) (targets []picked, fixed []string, err error) {
	if !oc.many {
		return []picked{{}}, args, nil
	}
	listed := url.Values{}
	for _, p := range oc.list.query {
		shared := slices.ContainsFunc(oc.query, func(own parameter) bool { return own.path == p.path })
		if value := oc.given(p.flag()); value != "" && shared {
			listed.Set(p.path, value)
		}
	}
	last := len(oc.named) - 1
	targets, err = o.pick(ctx, c, oc.list, listed, args[last:])
	return targets, args[:last], err
}

// invocation is an operation with what its command line says: fixed are the arguments that all its targets share.
type invocation struct {
	operationCommand
	cmd   *cobra.Command
	c     *client
	fixed []string
	body  map[string]any
}

// argumentsOf are the names a target fills into the path and body, with a fresh time and id.
func (in invocation) argumentsOf(target picked) map[string]string {
	arguments := map[string]string{"now": time.Now().UTC().Format(time.RFC3339), "id": uuid.NewString()}
	given := in.fixed
	if len(given) < len(in.named) {
		given = append(slices.Clone(given), target.name)
	}
	for i, name := range in.named {
		arguments[name] = given[i]
	}
	return arguments
}

// question is what is asked before the operation is done: what it does, to what, with which body.
func (in invocation) question(targets []picked) string {
	command := strings.Join(append(strings.Fields(in.use)[:2:2], in.fixed...), " ")
	what := in.short
	for _, target := range targets {
		what += "\n  " + strings.TrimSpace(command+" "+target.shown)
		for _, p := range in.query {
			if value := in.given(p.flag()); value != "" {
				what += " --" + p.flag() + " " + value
			}
		}
	}
	if in.body != nil {
		hidden := slices.Clone(in.private)
		for _, secret := range in.secretFlags {
			hidden = append(hidden, secret.path)
		}
		body := in.body
		for _, path := range hidden {
			if lookup(body, path) != nil {
				body = put(body, path, "(not shown)")
			}
		}
		data, _ := json.Marshal(body)
		what += "\n  " + string(data)
	}
	return strings.TrimSpace(what + "\n" + in.note)
}

// request does an operation once.
func (o *options) request(in invocation, target picked) error {
	arguments := in.argumentsOf(target)
	address := fillPath(in.path, func(name string) string { return arguments[name] })
	query, err := in.queryOf(arguments, target.namespace)
	if err != nil {
		return err
	}
	if in.columns != "" {
		return o.printList(in.cmd, in.c, in.operation, address, query)
	}
	address = withQuery(address, query)
	body := in.bodyOf(arguments)
	switch {
	case in.raw:
		return in.writeRaw(address)
	case in.sealed:
		return in.writeSealed(address, body)
	}
	answer, err := in.c.call(in.cmd.Context(), in.method, address, body)
	if err != nil {
		return err
	}
	if err := o.printAnswer(in.cmd, in.operation, answer); err != nil || !in.follow {
		return err
	}
	path := fillPath(in.wait.path, func(name string) string {
		if field, ok := strings.CutPrefix(name, "."); ok {
			return text(answer, field)
		}
		return cmp.Or(arguments[name], text(body, name))
	})
	return in.c.follow(in.cmd, *in.wait, path, answer, in.timeout)
}

// queryOf is the query by the flags, where one that is not given may default to what the named Node is; namespace is
// that of the row --select found.
func (in invocation) queryOf(arguments map[string]string, namespace string) (url.Values, error) {
	fromNode := func(p parameter) bool { return p.ofNode != nil && in.given(p.flag()) == "" }
	var at place
	if slices.ContainsFunc(in.query, fromNode) {
		var err error
		if at, err = in.c.place(in.cmd.Context(), arguments["name"], cmp.Or(in.given("namespace"), namespace), in.given("cluster-id")); err != nil {
			return nil, err
		}
	}
	query := url.Values{}
	for _, p := range in.query {
		value := in.given(p.flag())
		if fromNode(p) {
			value = p.ofNode(at)
		}
		if value != "" {
			query.Set(p.path, value)
		}
	}
	return query, nil
}

// bodyOf is the operation's own body with what the command line gives put into it; nil when there is neither.
func (in invocation) bodyOf(arguments map[string]string) any {
	own, _ := fillTexts(decode([]byte(in.operation.body)), arguments).(map[string]any)
	if body := merge(own, in.body); body != nil {
		return body
	}
	return nil
}

func (in invocation) writeRaw(address string) error {
	return writeOut(in.cmd, in.out, false, func() (io.ReadCloser, error) {
		response, err := in.c.send(in.cmd.Context(), in.method, address, "", nil)
		if err != nil {
			return nil, err
		}
		return response.Body, nil
	})
}

func (in invocation) writeSealed(address string, body any) error {
	return writeOut(in.cmd, in.out, true, func() (io.ReadCloser, error) {
		answer, err := in.c.call(in.cmd.Context(), in.method, address, body)
		if err != nil {
			return nil, err
		}
		if failed := text(answer, "delivery_error"); failed != "" {
			fmt.Fprintln(in.cmd.ErrOrStderr(), "The token is not delivered to its clusters; rotate it to deliver again:", failed)
		}
		data, err := json.MarshalIndent(answer, "", "  ")
		return io.NopCloser(bytes.NewReader(append(data, '\n'))), err
	})
}

func (o *options) printList(cmd *cobra.Command, c *client, op operation, address string, query url.Values) error {
	op.path = address
	selectors, err := parseSelectors(o.selects)
	if err != nil {
		return err
	}
	listed, err := c.listed(cmd.Context(), op, query)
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
	table(cmd.OutOrStdout(), rows, strings.TrimPrefix(op.columns, "*"))
	return nil
}

// printAnswer prints what was read, and of what was done the object's name and phase: -o json has the rest.
func (o *options) printAnswer(cmd *cobra.Command, op operation, answer any) error {
	if op.method == "GET" || o.output != "table" {
		return printValue(cmd.OutOrStdout(), answer, o.output)
	}
	object, _ := answer.(map[string]any)
	if inner, ok := object["data"].(map[string]any); ok {
		answer = inner
	}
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
