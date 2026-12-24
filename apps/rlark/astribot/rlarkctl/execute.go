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

// command is an operation as a cobra command; list is its group's.
func (o *options) command(op, list operation) *cobra.Command {
	words := strings.Fields(op.use)
	_, use, _ := strings.Cut(op.use, " ")
	cmd := &cobra.Command{Use: use, Short: op.short, Long: op.short + ".\n\n" + op.method + " " + op.path}
	if op.unasked != "" {
		cmd.Long += "\nIt does not ask first: " + op.unasked + "."
	}
	var named []string
	many := false
	for _, word := range words[2:] {
		if name, ok := strings.CutPrefix(word, "<"); ok {
			name, many = strings.CutSuffix(strings.TrimSuffix(name, ">"), "...")
			named = append(named, name)
		}
	}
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
	f := defineFlags(cmd, op)

	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		c, err := o.client()
		if err != nil {
			return err
		}
		var filling []string
		if op.fill != nil {
			args, filling = args[:len(named)], args[len(named):]
		}
		body, err := f.body(cmd, c, op, filling)
		if err != nil {
			return err
		}
		targets, fixed, err := o.targetsOf(ctx, c, list, f, op.query, len(named), many, args)
		if err != nil {
			return err
		}
		if own, ok := decode([]byte(op.body)).(map[string]any); ok {
			if field := disagreement(own, body, argumentsOf(named, fixed, targets[0])); field != "" {
				return fmt.Errorf("the body's %s is not what the command says", field)
			}
		}
		in := invocation{operation: op, commandFlags: f, cmd: cmd, c: c, body: body}
		if op.method != "GET" && op.unasked == "" {
			if err := o.confirm(cmd, in.question(append(words[:2:2], fixed...), targets)); err != nil {
				return err
			}
		}
		do := func(target picked) error { return o.request(in, argumentsOf(named, fixed, target), target.namespace) }
		if op.together {
			return atOnce(cmd, targets, do)
		}
		return inTurn(targets, do)
	}
	return cmd
}

// targetsOf splits the arguments into those fixed for every target and the targets: with <name...> the last
// arguments or the rows --select picks, otherwise one target. The list is asked for with what the two commands have in
// common, such as the cluster.
func (o *options) targetsOf(ctx context.Context, c *client, list operation, f *commandFlags, query string, named int, many bool, args []string) ([]picked, []string, error) {
	if !many {
		return []picked{{}}, args, nil
	}
	listed := url.Values{}
	for _, p := range parameters(list.query) {
		if value, ok := f.values[p.flag()]; ok && *value != "" && strings.Contains(query, p.path) {
			listed.Set(p.path, *value)
		}
	}
	targets, err := o.pick(ctx, c, list, listed, args[named-1:])
	return targets, args[:named-1], err
}

// argumentsOf are the names a target fills into the path and body, with a fresh time and id.
func argumentsOf(named, fixed []string, target picked) map[string]string {
	arguments := map[string]string{"now": time.Now().UTC().Format(time.RFC3339), "id": uuid.NewString()}
	given := fixed
	if len(fixed) < len(named) {
		given = append(slices.Clone(fixed), target.name)
	}
	for i, name := range named {
		arguments[name] = given[i]
	}
	return arguments
}

// invocation is an operation with what its command line says, before its arguments.
type invocation struct {
	operation
	*commandFlags
	cmd  *cobra.Command
	c    *client
	body map[string]any
}

// given is a flag's value; "" of a flag the operation does not have.
func (in invocation) given(flag string) string {
	if value, ok := in.values[flag]; ok {
		return *value
	}
	return ""
}

// question is what is asked before the operation is done: what it does, to what, with which body.
func (in invocation) question(command []string, targets []picked) string {
	what := in.short
	for _, target := range targets {
		what += "\n  " + strings.TrimSpace(strings.Join(command, " ")+" "+target.shown)
		for _, p := range in.queryFlags {
			if value := in.given(p.flag()); value != "" {
				what += " --" + p.flag() + " " + value
			}
		}
	}
	if in.body != nil {
		body := in.body
		for _, hidden := range append(in.secretFlags, parameters(in.private)...) {
			if lookup(body, hidden.path) != nil {
				body = put(body, hidden.path, "(not shown)")
			}
		}
		data, _ := json.Marshal(body)
		what += "\n  " + string(data)
	}
	return strings.TrimSpace(what + "\n" + in.note)
}

// request does an operation once; namespace is that of the row --select found.
func (o *options) request(in invocation, arguments map[string]string, namespace string) error {
	op, cmd, c, body := in.operation, in.cmd, in.c, in.body
	ctx := cmd.Context()
	address := fillPath(op.path, func(name string) string { return arguments[name] })
	parameters := url.Values{}
	var place map[string]string
	for _, p := range in.queryFlags {
		value := in.given(p.flag())
		if value == "" && strings.HasPrefix(p.value, "@") {
			if place == nil {
				var err error
				if place, err = c.place(ctx, arguments["name"], cmp.Or(in.given("namespace"), namespace), in.given("cluster-id")); err != nil {
					return err
				}
			}
			value = place[p.value]
		}
		if value != "" {
			parameters.Set(p.path, value)
		}
	}
	if op.columns != "" {
		return o.printList(cmd, c, op, address, parameters)
	}
	if op.body != "" {
		base := fillTexts(decode([]byte(op.body)), arguments).(map[string]any)
		body = merge(base, body)
	}
	var sent any
	if body != nil {
		sent = body
	}
	if op.raw {
		return writeOut(cmd, in.out, false, func() (io.ReadCloser, error) {
			response, err := c.send(ctx, op.method, withQuery(address, parameters), "", nil)
			if err != nil {
				return nil, err
			}
			return response.Body, nil
		})
	}
	if op.sealed {
		return writeOut(cmd, in.out, true, func() (io.ReadCloser, error) {
			answer, err := c.call(ctx, op.method, withQuery(address, parameters), sent)
			if err != nil {
				return nil, err
			}
			if failed := text(answer, "delivery_error"); failed != "" {
				fmt.Fprintln(cmd.ErrOrStderr(), "The token is not delivered to its clusters; rotate it to deliver again:", failed)
			}
			data, err := json.MarshalIndent(answer, "", "  ")
			return io.NopCloser(bytes.NewReader(append(data, '\n'))), err
		})
	}
	answer, err := c.call(ctx, op.method, withQuery(address, parameters), sent)
	if err != nil {
		return err
	}
	if err := o.printAnswer(cmd, op, answer); err != nil || !in.follow {
		return err
	}
	path := fillPath(op.wait.path, func(name string) string {
		if field, ok := strings.CutPrefix(name, "."); ok {
			return text(answer, field)
		}
		return cmp.Or(arguments[name], text(body, name))
	})
	return c.follow(cmd, *op.wait, path, answer, in.timeout)
}

func (o *options) printList(cmd *cobra.Command, c *client, op operation, address string, query url.Values) error {
	op.path = address
	rows, _, err := o.rows(cmd.Context(), c, op, query)
	if err != nil {
		return err
	}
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
