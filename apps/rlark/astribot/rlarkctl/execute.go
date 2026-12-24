package rlarkctl

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
)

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
	flags := defineFlags(cmd, op)
	cmd.RunE = o.api(func(cmd *cobra.Command, c *client, args []string) error {
		in := &invocation{options: o, cmd: cmd, client: c, group: group, operation: op, list: list, flags: flags}
		return in.perform(args)
	})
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

// invocation is an operation as its command line runs it: group and list are its group's, given is what the command line
// puts into the body.
type invocation struct {
	options   *options
	cmd       *cobra.Command
	client    *client
	group     string
	operation operation
	list      operation
	flags     *commandFlags
	given     object
}

// aimed is one request of an operation: the target it is asked about by, and all the operation's arguments.
type aimed struct {
	picked
	args []string
}

// perform does the operation for every target of the command line, once it is agreed to.
func (in *invocation) perform(args []string) error {
	op := in.operation
	var filling []string
	if op.body.filling != nil {
		named := len(op.arguments.names)
		args, filling = args[:named], args[named:]
	}
	var err error
	if in.given, err = in.flags.givenBody(in.cmd, in.client, op.body, filling); err != nil {
		return err
	}
	requests, err := in.requests(args)
	if err != nil {
		return err
	}
	if op.body.own != nil {
		if field := conflictingField(op.body.own(requests[0].args), in.given); field != "" {
			return fmt.Errorf("the body's %s is not what the command says", field)
		}
	}
	if op.method != http.MethodGet && op.unasked == "" {
		if err := in.options.confirm(in.cmd, in.question(requests)); err != nil {
			return err
		}
	}
	if op.together {
		return atOnce(in.cmd, requests, in.request)
	}
	return inTurn(requests, in.request)
}

// requests are what the command line asks for: one request with all the arguments, or with <name...> one for each name,
// or for each row that --select picks.
func (in *invocation) requests(args []string) ([]aimed, error) {
	if !in.operation.arguments.each {
		return []aimed{{picked: picked{shown: strings.Join(args, " ")}, args: args}}, nil
	}
	last := len(in.operation.arguments.names) - 1
	shared, names := args[:last], args[last:]
	targets, err := in.options.pick(in.cmd.Context(), in.client, in.list, in.listQuery(), names)
	if err != nil {
		return nil, err
	}
	requests := make([]aimed, len(targets))
	for i, target := range targets {
		requests[i].args = append(slices.Clone(shared), target.name)
		target.shown = strings.Join(append(slices.Clone(shared), target.shown), " ")
		requests[i].picked = target
	}
	return requests, nil
}

// listQuery asks the group's list with what the two commands have in common, such as the cluster.
func (in *invocation) listQuery() url.Values {
	query := url.Values{}
	for _, p := range in.list.query {
		shared := slices.ContainsFunc(in.operation.query, func(own parameter) bool { return own.path == p.path })
		if value := in.flags.value(p.flag()); value != "" && shared {
			query.Set(p.path, value)
		}
	}
	return query
}

// question is what is asked before the operation is done: what it does, to what, with which body.
func (in *invocation) question(requests []aimed) string {
	op := in.operation
	what := op.short
	for _, one := range requests {
		what += "\n  " + strings.TrimSpace(in.group+" "+op.verb+" "+one.shown)
		for _, p := range op.query {
			if value := in.flags.value(p.flag()); value != "" {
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
func (in *invocation) shownBody() object {
	hidden := slices.Clone(in.operation.body.private)
	for _, secret := range in.operation.body.secrets {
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

// request makes one request of the operation, prints its answer and, with --wait, follows what it started.
func (in *invocation) request(one aimed) error {
	op := in.operation
	address := op.address(one.args)
	query, err := in.queryOf(one)
	if err != nil {
		return err
	}
	if op.answer.kind == listAnswer {
		return in.options.printList(in.cmd, in.client, address, op.answer, query)
	}
	address = withQuery(address, query)
	body := in.bodyOf(one.args)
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
	if err := in.options.printAnswer(in.cmd, op, answer); err != nil || !in.flags.follow {
		return err
	}
	answered, err := recordOf(answer)
	if err != nil {
		return err
	}
	path := op.wait.path(started{args: one.args, given: in.given, answered: answered})
	return in.client.follow(in.cmd, *op.wait, path, answered, in.flags.timeout)
}

// queryOf is the query by the flags, where one that is not given may default to what the Node of the first argument is.
func (in *invocation) queryOf(one aimed) (url.Values, error) {
	op, flags := in.operation, in.flags
	fromNode := func(p parameter) bool { return p.ofNode != nil && flags.value(p.flag()) == "" }
	var at place
	if slices.ContainsFunc(op.query, fromNode) {
		var err error
		namespace := cmp.Or(flags.value("namespace"), one.namespace)
		if at, err = in.client.place(in.cmd.Context(), one.args[0], namespace, flags.value("cluster-id")); err != nil {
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
func (in *invocation) bodyOf(args []string) any {
	form, body := in.operation.body, in.given
	if form.own != nil {
		body = merge(form.own(args), body)
	}
	if _, given := body[form.id.name]; form.id.name != "" && !given {
		body = merge(body, object{form.id.name: form.id.prefix + uuid.NewString()})
	}
	if body == nil {
		return nil
	}
	return body
}

func (in *invocation) writeRaw(address string) error {
	return writeOut(in.cmd, in.flags.out, false, func() (io.ReadCloser, error) {
		response, err := in.client.send(in.cmd.Context(), in.operation.method, address, "", nil)
		if err != nil {
			return nil, err
		}
		return response.Body, nil
	})
}

func (in *invocation) writeSealed(address string, body any) error {
	return writeOut(in.cmd, in.flags.out, true, func() (io.ReadCloser, error) {
		answer, err := in.client.call(in.cmd.Context(), in.operation.method, address, body)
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
