package rlarkctl

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
)

// operationCommand is an operation as its command knows it: group and list are its group's.
type operationCommand struct {
	group     string
	operation operation
	list      operation
	flags     *commandFlags
}

// command is an operation of a group as a cobra command; list is the group's.
func (o *options) command(group string, op, list operation) *cobra.Command {
	cmd := &cobra.Command{Use: op.use(), Short: op.short, Long: op.short + ".\n\n" + op.method + " " + op.path}
	if op.unasked != "" {
		cmd.Long += "\nIt does not ask first: " + op.unasked + "."
	}
	names, each := op.arguments.names, op.arguments.each
	switch {
	case each && len(names) == 1 && list.answer.kind == listAnswer:
		o.selectFlag(cmd)
	case each, op.body.filling != nil:
		cmd.Args = cobra.MinimumNArgs(len(names))
	default:
		cmd.Args = cobra.ExactArgs(len(names))
	}
	if op.answer.kind == listAnswer {
		o.selectFlag(cmd)
	}
	oc := operationCommand{group: group, operation: op, list: list, flags: defineFlags(cmd, op)}
	cmd.RunE = o.api(func(cmd *cobra.Command, c *client, args []string) error { return o.perform(cmd, c, oc, args) })
	return cmd
}

// use is the operation's command line: "<verb> <name>…", with <name...> for several, and what its body is filled from.
func (op operation) use() string {
	use := op.verb
	for i, name := range op.arguments.names {
		if op.arguments.each && i == len(op.arguments.names)-1 {
			name += "..."
		}
		use += " <" + name + ">"
	}
	if op.body.filling != nil {
		use += " " + op.body.filling.usage
	}
	return use
}

// perform does an operation for every target of the command line, once it is agreed to.
func (o *options) perform(cmd *cobra.Command, c *client, oc operationCommand, args []string) error {
	op := oc.operation
	var filling []string
	if op.body.filling != nil {
		named := len(op.arguments.names)
		args, filling = args[:named], args[named:]
	}
	given, err := oc.flags.givenBody(cmd, c, op.body, filling)
	if err != nil {
		return err
	}
	targets, fixed, err := o.targetsOf(cmd.Context(), c, oc, args)
	if err != nil {
		return err
	}
	in := invocation{command: oc, cmd: cmd, client: c, fixed: fixed, given: given}
	if own, ok := decode([]byte(op.body.template)).(map[string]any); ok {
		if field := disagreement(own, given, in.argumentsOf(targets[0])); field != "" {
			return fmt.Errorf("the body's %s is not what the command says", field)
		}
	}
	if op.method != http.MethodGet && op.unasked == "" {
		if err := o.confirm(cmd, in.question(targets)); err != nil {
			return err
		}
	}
	do := func(target picked) error { return o.request(in, target) }
	if op.together {
		return atOnce(cmd, targets, do)
	}
	return inTurn(targets, do)
}

// targetsOf splits the arguments into those fixed for every target and the targets: with <name...> the last
// arguments or the rows --select picks, otherwise one target. The list is asked for with what the two commands have in
// common, such as the cluster.
func (o *options) targetsOf(ctx context.Context, c *client, oc operationCommand, args []string) (targets []picked, fixed []string, err error) {
	if !oc.operation.arguments.each {
		return []picked{{}}, args, nil
	}
	listed := url.Values{}
	for _, p := range oc.list.query {
		shared := slices.ContainsFunc(oc.operation.query, func(own parameter) bool { return own.path == p.path })
		if value := oc.flags.value(p.flag()); value != "" && shared {
			listed.Set(p.path, value)
		}
	}
	last := len(oc.operation.arguments.names) - 1
	targets, err = o.pick(ctx, c, oc.list, listed, args[last:])
	return targets, args[:last], err
}

// invocation is an operation with what its command line says: fixed are the arguments that all its targets share, given
// is what is put into the body of the operation's own.
type invocation struct {
	command operationCommand
	cmd     *cobra.Command
	client  *client
	fixed   []string
	given   map[string]any
}

// argumentsOf are the names a target fills into the path and body, with a fresh time and id.
func (in invocation) argumentsOf(target picked) map[string]string {
	filled := map[string]string{"now": time.Now().UTC().Format(time.RFC3339), "id": uuid.NewString()}
	values := append(slices.Clone(in.fixed), target.name)
	for i, name := range in.command.operation.arguments.names {
		filled[name] = values[i]
	}
	return filled
}

// question is what is asked before the operation is done: what it does, to what, with which body.
func (in invocation) question(targets []picked) string {
	op, flags := in.command.operation, in.command.flags
	command := strings.Join(append([]string{in.command.group, op.verb}, in.fixed...), " ")
	what := op.short
	for _, target := range targets {
		what += "\n  " + strings.TrimSpace(command+" "+target.shown)
		for _, p := range op.query {
			if value := flags.value(p.flag()); value != "" {
				what += " --" + p.flag() + " " + value
			}
		}
	}
	if in.given != nil {
		data, _ := json.Marshal(in.shownBody())
		what += "\n  " + string(data)
	}
	return strings.TrimSpace(what + "\n" + op.note)
}

// shownBody is the given body without the values of its secrets.
func (in invocation) shownBody() map[string]any {
	hidden := slices.Clone(in.command.operation.body.private)
	for _, secret := range in.command.operation.body.secrets {
		hidden = append(hidden, secret.path)
	}
	body := in.given
	for _, path := range hidden {
		if lookup(body, path) != nil {
			body = put(body, path, "(not shown)")
		}
	}
	return body
}

// request does an operation once.
func (o *options) request(in invocation, target picked) error {
	op := in.command.operation
	arguments := in.argumentsOf(target)
	address := fillPath(op.path, func(name string) string { return arguments[name] })
	query, err := in.queryOf(arguments, target.namespace)
	if err != nil {
		return err
	}
	if op.answer.kind == listAnswer {
		op.path = address
		return o.printList(in.cmd, in.client, op, query)
	}
	address = withQuery(address, query)
	body := in.bodyOf(arguments)
	switch op.answer.kind {
	case rawAnswer:
		return in.writeRaw(address)
	case sealedAnswer:
		return in.writeSealed(address, body)
	}
	answer, err := in.client.call(in.cmd.Context(), op.method, address, body)
	if err != nil {
		return err
	}
	if err := o.printAnswer(in.cmd, op, answer); err != nil || !in.command.flags.follow {
		return err
	}
	path := fillPath(op.wait.path, func(name string) string {
		if field, ok := strings.CutPrefix(name, "."); ok {
			return text(answer, field)
		}
		return cmp.Or(arguments[name], text(body, name))
	})
	return in.client.follow(in.cmd, *op.wait, path, answer, in.command.flags.timeout)
}

// queryOf is the query by the flags, where one that is not given may default to what the named Node is; namespace is
// that of the row --select found.
func (in invocation) queryOf(arguments map[string]string, namespace string) (url.Values, error) {
	op, flags := in.command.operation, in.command.flags
	fromNode := func(p parameter) bool { return p.ofNode != nil && flags.value(p.flag()) == "" }
	var at place
	if slices.ContainsFunc(op.query, fromNode) {
		var err error
		namespace = cmp.Or(flags.value("namespace"), namespace)
		if at, err = in.client.place(in.cmd.Context(), arguments["name"], namespace, flags.value("cluster-id")); err != nil {
			return nil, err
		}
	}
	query := url.Values{}
	for _, p := range op.query {
		value := flags.value(p.flag())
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
	own, _ := fillTexts(decode([]byte(in.command.operation.body.template)), arguments).(map[string]any)
	if body := merge(own, in.given); body != nil {
		return body
	}
	return nil
}

func (in invocation) writeRaw(address string) error {
	return writeOut(in.cmd, in.command.flags.out, false, func() (io.ReadCloser, error) {
		response, err := in.client.send(in.cmd.Context(), in.command.operation.method, address, "", nil)
		if err != nil {
			return nil, err
		}
		return response.Body, nil
	})
}

func (in invocation) writeSealed(address string, body any) error {
	return writeOut(in.cmd, in.command.flags.out, true, func() (io.ReadCloser, error) {
		answer, err := in.client.call(in.cmd.Context(), in.command.operation.method, address, body)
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
