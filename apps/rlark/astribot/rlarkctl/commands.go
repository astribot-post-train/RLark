package rlarkctl

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"golang.org/x/term"
	"sigs.k8s.io/yaml"
)

// options are the flags every API command has.
type options struct {
	target
	output  string
	yes     bool
	selects []string
}

// apiCommands are login, api, wait and the groups of operations and composites. station register, which does not go
// through the API, is under the same station as the records.
func apiCommands() []*cobra.Command {
	o := &options{}
	byGroup := map[string]*cobra.Command{"station": stationCommand()}
	var commands []*cobra.Command
	for _, group := range groups {
		cmd, ok := byGroup[group.name]
		if !ok {
			cmd = &cobra.Command{Use: group.name}
			byGroup[group.name] = cmd
		}
		cmd.Short = group.short
		o.flags(cmd)
		commands = append(commands, cmd)
	}
	lists := map[string]operation{}
	for _, op := range operations() {
		if _, verb, _ := strings.Cut(op.use, " "); verb == "list" {
			lists[strings.Fields(op.use)[0]] = op
		}
	}
	for _, op := range operations() {
		group := strings.Fields(op.use)[0]
		byGroup[group].AddCommand(o.command(op, lists[group]))
	}
	byGroup["job"].AddCommand(o.jobWait(lists["job"]), o.jobCleanStart(lists["job"]), o.jobLogs())
	byGroup["pod"].AddCommand(o.podTerminal(), o.podUpload(), o.podDownload())
	byGroup["node"].AddCommand(o.nodeRemove(lists["node"]))
	byGroup["robot"].AddCommand(o.robotPower(lists["robot"]), o.robotStopMove(lists["robot"]), o.robotHolder("takeover", "rlark", lists["robot"]),
		o.robotHolder("return", "vendor", lists["robot"]), o.robotReboot())
	byGroup["network"].AddCommand(o.networkRelay(), o.networkDiscovery())
	byGroup["addon"].AddCommand(o.addonConfigure())
	byGroup["storage"].AddCommand(o.storageUpload(), o.storageDownload())
	byGroup["sshkey"].AddCommand(o.sshKeyDelete())
	byGroup["user"].AddCommand(o.userDisabled("disable", true), o.userDisabled("enable", false))
	commands = append(commands, loginCommand(&o.target), logoutCommand(), o.apiCommand(), o.waitCommand())
	for _, cmd := range commands {
		quiet(cmd)
	}
	return commands
}

// quiet: what the server refuses is not a mistake in the command line, whose usage would hide it.
func quiet(cmd *cobra.Command) {
	cmd.SilenceUsage = true
	for _, below := range cmd.Commands() {
		quiet(below)
	}
}

func (o *options) flags(cmd *cobra.Command) {
	flags := cmd.PersistentFlags()
	o.target.flags(flags)
	flags.StringVarP(&o.output, "output", "o", "table", "table, json or yaml")
	flags.BoolVarP(&o.yes, "yes", "y", false, "Do it without asking")
}

// confirm says what is about to happen and goes on at yes; nothing is asked of a program, which must say --yes.
func (o *options) confirm(cmd *cobra.Command, what string) error {
	fmt.Fprintln(cmd.ErrOrStderr(), what)
	if o.yes {
		return nil
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return errors.New("not done: there is no terminal to ask at; add --yes")
	}
	fmt.Fprint(cmd.ErrOrStderr(), "yes to go on: ")
	if answer, _ := bufio.NewReader(os.Stdin).ReadString('\n'); strings.TrimSpace(answer) != "yes" {
		return errors.New("not done")
	}
	return nil
}

// parameter is one entry of an operation's query, fields or secrets.
type parameter struct {
	path, kind, value  string
	required, fromFile bool
}

func (p parameter) flag() string {
	parts := segments(p.path)
	name := regexp.MustCompile(`([a-z0-9])([A-Z])`).ReplaceAllString(parts[len(parts)-1], "$1-$2")
	if p.fromFile {
		name += "-file"
	}
	return strings.ToLower(strings.ReplaceAll(name, "_", "-"))
}

func parameters(spec string) []parameter {
	var list []parameter
	for _, entry := range strings.Fields(spec) {
		p := parameter{kind: "string"}
		entry, p.value, _ = strings.Cut(entry, "=")
		entry, p.required = strings.CutSuffix(entry, "!")
		p.path, p.kind, _ = strings.Cut(entry, ":")
		list = append(list, p)
	}
	return list
}

// clusterNamespace is the management namespace of a cluster's Nodes.
func (c *client) clusterNamespace(ctx context.Context, cluster string) (string, error) {
	rows, err := c.rows(ctx, "/api/v1/clusters")
	if err != nil {
		return "", err
	}
	rows, _ = selected(rows, []string{"id=" + cluster})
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
	clusters, _ = selected(clusters, []string{"agentNamespace=" + namespace})
	for _, row := range clusters {
		place["@cluster"] = text(row, "id")
	}
	return place, nil
}

// nodeNamed is the Node of a name in a list of them, in the namespace given or whichever it is in.
func nodeNamed(rows []any, name, namespace string) (any, error) {
	selects := []string{"metadata.name=" + name}
	if namespace != "" {
		selects = append(selects, "metadata.namespace="+namespace)
	}
	rows, _ = selected(rows, selects)
	if len(rows) != 1 {
		var namespaces []string
		for _, row := range rows {
			namespaces = append(namespaces, text(row, "metadata.namespace"))
		}
		return nil, fmt.Errorf("%d Nodes are named %s %v: give --namespace or --cluster-id, whichever the command has", len(rows), name, namespaces)
	}
	return rows[0], nil
}

// picked is what a command acts on: shown is how it is asked about, namespace the one of the row --select found.
type picked struct{ name, namespace, shown string }

func (p picked) String() string { return p.name }

// inTurn does one thing for each of several, one after the other: the failures are named, and none keeps the others
// from being done.
func inTurn[T fmt.Stringer](targets []T, do func(T) error) error {
	var failed error
	for _, target := range targets {
		err := do(target)
		if err != nil && len(targets) > 1 {
			err = fmt.Errorf("%s: %w", target, err)
		}
		failed = errors.Join(failed, err)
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
		group.Go(func() {
			failures[i] = do(target)
			if failures[i] != nil && len(targets) > 1 {
				failures[i] = fmt.Errorf("%s: %w", target, failures[i])
			}
		})
	}
	group.Wait()
	return errors.Join(failures...)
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
	// A mistyped path is in no row: != would act on all of them. A column of the list may be empty in all.
	for _, s := range o.selects {
		path := s[:strings.IndexAny(s, "=!~")]
		known := slices.ContainsFunc(strings.Fields(list.columns), func(column string) bool { return strings.HasSuffix(column, "="+path) })
		if !known && !slices.ContainsFunc(listed, func(row any) bool { return lookup(row, path) != nil }) {
			return nil, fmt.Errorf("--select %q: nothing listed has %s", s, path)
		}
	}
	columns := strings.Fields(list.columns)
	_, name, _ := strings.Cut(columns[0], "=")
	_, label, _ := strings.Cut(columns[1], "=")
	for _, row := range rows {
		targets = append(targets, picked{text(row, name), text(row, "metadata.namespace"), strings.TrimSpace(text(row, name) + " " + text(row, label))})
	}
	return targets, nil
}

// shown are the targets as they are asked about, a line each.
func shown(targets []picked) string {
	lines := ""
	for _, target := range targets {
		lines += "\n  " + target.shown
	}
	return lines
}

// rows are those --select selects, and all of the list.
func (o *options) rows(ctx context.Context, c *client, list operation, query url.Values) (kept, listed []any, err error) {
	answer, err := c.list(ctx, list.path, query)
	if err != nil {
		return nil, nil, err
	}
	listed, _ = items(answer)
	if list.only != "" {
		listed, _ = selected(listed, []string{list.only})
	}
	kept, err = selected(listed, o.selects)
	return kept, listed, err
}

func (o *options) selectFlag(cmd *cobra.Command) {
	cmd.Flags().StringArrayVar(&o.selects, "select", nil, "Only those of the group's list where <path>=<value>, <path>!=<value> or <path>~<part> (repeatable, all hold)")
}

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
	flags := cmd.Flags()
	query, fields, secrets := parameters(op.query), parameters(op.fields), parameters(op.secrets)
	values := map[string]*string{}
	define := func(p parameter, usage string) {
		value := p.value
		if strings.HasPrefix(value, "@") {
			usage, value = usage+" (default: the Node's)", ""
		}
		values[p.flag()] = flags.String(p.flag(), value, usage)
	}
	for _, p := range query {
		define(p, "Query parameter "+p.path)
		if p.required {
			_ = cmd.MarkFlagRequired(p.flag())
		}
	}
	for _, p := range fields {
		usage := "Body field " + p.path
		switch p.kind {
		case "list":
			usage += " (a,b,…)"
		case "map":
			usage += " (key=value,…)"
		case "number", "bool":
			usage += " (" + p.kind + ")"
		}
		if p.required {
			usage += ", required here or in the body"
		}
		define(p, usage)
	}
	for i, p := range secrets {
		p.path, p.required = strings.CutSuffix(p.path, "?")
		p.required, p.fromFile = !p.required, true
		secrets[i] = p
		define(p, "A file with "+p.path+secretUsage(p.required))
	}
	var data, file, out string
	if op.fields != "" || op.takesBody {
		flags.StringVarP(&data, "data", "d", "", "The body, JSON or YAML; the flags' fields are put into it")
		flags.StringVarP(&file, "file", "f", "", "A file with the body, JSON or YAML (-: standard input)")
		cmd.MarkFlagsMutuallyExclusive("data", "file")
	}
	if op.takesBody {
		cmd.MarkFlagsOneRequired("data", "file")
	}
	if op.sealed || op.raw {
		flags.StringVar(&out, "out", "", "The file the answer goes to (-: the terminal)")
	}
	if op.sealed {
		_ = cmd.MarkFlagRequired("out")
	}
	var all bool
	if op.allOf != "" {
		flags.BoolVar(&all, "all", false, "Every cluster there is, instead of naming them")
	}
	var follow bool
	var timeout time.Duration
	if op.wait != nil {
		waitFlags(cmd, &follow, &timeout)
	}

	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		c, err := o.client()
		if err != nil {
			return err
		}
		body, err := readBody(cmd, data, file)
		if err != nil {
			return err
		}
		if op.fill != nil {
			filled, err := op.fill(args[len(named):])
			if err != nil {
				return err
			}
			body = merge(body, filled)
			args = args[:len(named)]
		}
		for _, p := range fields {
			set := flags.Changed(p.flag())
			if set || *values[p.flag()] != "" && lookup(body, p.path) == nil {
				value, err := fieldValue(p.kind, *values[p.flag()])
				if err != nil {
					return fmt.Errorf("--%s: %w", p.flag(), err)
				}
				body = put(body, p.path, value)
			}
			if p.required && lookup(body, p.path) == nil {
				return fmt.Errorf("--%s is required", p.flag())
			}
		}
		for _, p := range secrets {
			if lookup(body, p.path) != nil {
				continue
			}
			value, err := readSecret(cmd, p, *values[p.flag()])
			if err != nil {
				return err
			}
			if value != "" {
				body = put(body, p.path, value)
			}
		}
		if op.allOf != "" {
			if body, err = c.everyCluster(ctx, body, op.allOf, all); err != nil {
				return err
			}
		}
		in := invocation{operation: op, cmd: cmd, c: c, query: query, values: values, body: body, out: out, follow: follow, timeout: timeout}
		targets := []picked{{}}
		if many {
			// The list is asked for with what the two have in common, such as the cluster.
			listed := url.Values{}
			for _, p := range parameters(list.query) {
				if value, ok := values[p.flag()]; ok && *value != "" && strings.Contains(op.query, p.path) {
					listed.Set(p.path, *value)
				}
			}
			if targets, err = o.pick(ctx, c, list, listed, args[len(named)-1:]); err != nil {
				return err
			}
			args = args[:len(named)-1]
		}
		argumentsOf := func(target picked) map[string]string {
			arguments := map[string]string{"now": time.Now().UTC().Format(time.RFC3339), "id": uuid.NewString()}
			given := args
			if many {
				given = append(slices.Clone(args), target.name)
			}
			for i, name := range named {
				arguments[name] = given[i]
			}
			return arguments
		}
		if own, ok := decode([]byte(op.body)).(map[string]any); ok {
			if field := disagreement(own, body, argumentsOf(targets[0])); field != "" {
				return fmt.Errorf("the body's %s is not what the command says", field)
			}
		}
		if op.method != "GET" && op.unasked == "" {
			if err := o.confirm(cmd, in.question(append(words[:2:2], args...), targets)); err != nil {
				return err
			}
		}
		do := func(target picked) error { return o.request(in, argumentsOf(target), target.namespace) }
		if strings.HasPrefix(words[0], "robot") { // a site's robots are set together; the rest one at a time
			return atOnce(cmd, targets, do)
		}
		return inTurn(targets, do)
	}
	return cmd
}

func secretUsage(required bool) string {
	if required {
		return " (else it is asked for at the terminal)"
	}
	return ""
}

// invocation is an operation with what its command line says, before its arguments.
type invocation struct {
	operation
	cmd     *cobra.Command
	c       *client
	query   []parameter
	values  map[string]*string
	body    map[string]any
	out     string
	follow  bool
	timeout time.Duration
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
		for _, p := range in.query {
			if value := in.given(p.flag()); value != "" {
				what += " --" + p.flag() + " " + value
			}
		}
	}
	if in.body != nil {
		body := in.body
		for _, hidden := range append(parameters(strings.ReplaceAll(in.secrets, "?", "")), parameters(in.private)...) {
			if lookup(body, hidden.path) != nil {
				body = put(body, hidden.path, "(not shown)")
			}
		}
		data, _ := json.Marshal(body)
		what += "\n  " + string(data)
	}
	return strings.TrimSpace(what + "\n" + in.note)
}

// disagreement is a field of what the command itself sends (an id it makes up excepted) that body has otherwise: the
// object asked about would not be the one acted on.
func disagreement(own, body map[string]any, arguments map[string]string) string {
	for key, value := range own {
		given, there := body[key]
		text, isText := value.(string)
		if !there || isText && strings.Contains(text, "{id}") {
			continue
		}
		if inner, ok := value.(map[string]any); ok {
			if object, ok := given.(map[string]any); !ok {
				return key
			} else if field := disagreement(inner, object, arguments); field != "" {
				return key + "." + field
			}
		} else if given != fillTexts(value, arguments) {
			return key
		}
	}
	return ""
}

// everyCluster keeps an empty list of clusters, which the server takes for all of them, from being sent: all names
// them, so that they are asked about and no others are meant.
func (c *client) everyCluster(ctx context.Context, body map[string]any, path string, all bool) (map[string]any, error) {
	named, _ := lookup(body, path).([]any)
	if all == (len(named) > 0) {
		return nil, errors.New("name the clusters, or give --all")
	}
	if !all {
		return body, nil
	}
	rows, err := c.rows(ctx, "/api/v1/clusters")
	if err == nil && len(rows) == 0 {
		err = errors.New("there are no clusters")
	}
	for _, row := range rows {
		named = append(named, text(row, "id"))
	}
	return put(body, path, named), err
}

// request does an operation once; namespace is that of the row --select found.
func (o *options) request(in invocation, arguments map[string]string, namespace string) error {
	op, cmd, c, body := in.operation, in.cmd, in.c, in.body
	ctx := cmd.Context()
	address := fillPath(op.path, func(name string) string { return arguments[name] })
	parameters := url.Values{}
	var place map[string]string
	for _, p := range in.query {
		value := in.given(p.flag())
		if value == "" && strings.HasPrefix(p.value, "@") {
			if place == nil {
				var err error
				if place, err = c.place(ctx, arguments["name"], firstOf(in.given("namespace"), namespace), in.given("cluster-id")); err != nil {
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
		return firstOf(arguments[name], text(body, name))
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

var placeholder = regexp.MustCompile(`\{([^}]+)\}`)

// fillPath puts values into a path's {name}; a {name...} keeps its slashes, which the console's proxy wants as they are.
func fillPath(path string, value func(string) string) string {
	return placeholder.ReplaceAllStringFunc(path, func(hole string) string {
		name, whole := strings.CutSuffix(strings.Trim(hole, "{}"), "...")
		parts := []string{value(name)}
		if whole {
			parts = strings.Split(parts[0], "/")
		}
		for i, part := range parts {
			parts[i] = url.PathEscape(part)
		}
		return strings.Join(parts, "/")
	})
}

// fillTexts puts arguments into the texts of a body.
func fillTexts(value any, arguments map[string]string) any {
	switch value := value.(type) {
	case string:
		return placeholder.ReplaceAllStringFunc(value, func(hole string) string { return arguments[strings.Trim(hole, "{}")] })
	case map[string]any:
		for key := range value {
			value[key] = fillTexts(value[key], arguments)
		}
	case []any:
		for i := range value {
			value[i] = fillTexts(value[i], arguments)
		}
	}
	return value
}

// merge puts over's members into base, object by object.
func merge(base, over map[string]any) map[string]any {
	if base == nil {
		return over
	}
	merged := maps.Clone(base)
	for key, value := range over {
		inner, isObject := value.(map[string]any)
		into, both := merged[key].(map[string]any)
		if isObject && both {
			value = merge(into, inner)
		}
		merged[key] = value
	}
	return merged
}

func put(body map[string]any, path string, value any) map[string]any {
	parts := segments(path)
	for _, part := range slices.Backward(parts) {
		value = map[string]any{part: value}
	}
	return merge(body, value.(map[string]any))
}

func fieldValue(kind, value string) (any, error) {
	switch kind {
	case "number":
		if _, err := strconv.ParseFloat(value, 64); err != nil {
			return nil, err
		}
		return json.Number(value), nil
	case "bool":
		return strconv.ParseBool(value)
	case "list":
		list := []any{}
		for _, part := range strings.Split(value, ",") {
			if part != "" {
				list = append(list, part)
			}
		}
		return list, nil
	case "map":
		set := map[string]any{}
		if strings.HasPrefix(value, "{") {
			return set, json.Unmarshal([]byte(value), &set)
		}
		for _, part := range strings.Split(value, ",") {
			key, val, ok := strings.Cut(part, "=")
			if !ok {
				return nil, fmt.Errorf("%q is not key=value", part)
			}
			set[key] = val
		}
		return set, nil
	}
	return value, nil
}

func readBody(cmd *cobra.Command, data, file string) (map[string]any, error) {
	if data == "" && file == "" {
		if cmd.Flags().Changed("data") || cmd.Flags().Changed("file") {
			return nil, errors.New("the body is empty")
		}
		return nil, nil
	}
	raw := []byte(data)
	var err error
	if file == "-" {
		raw, err = io.ReadAll(cmd.InOrStdin())
	} else if file != "" {
		raw, err = os.ReadFile(file)
	}
	if err != nil {
		return nil, err
	}
	if raw, err = yaml.YAMLToJSON(raw); err != nil {
		return nil, err
	}
	body, ok := decode(raw).(map[string]any)
	if !ok {
		return nil, errors.New("the body is not an object")
	}
	return body, nil
}

func readSecret(cmd *cobra.Command, p parameter, file string) (string, error) {
	if file != "" {
		data, err := os.ReadFile(file)
		return strings.TrimRight(string(data), "\r\n"), err
	}
	if !p.required {
		return "", nil
	}
	return askSecret(cmd, p.path, "--"+p.flag())
}

// askSecret reads what is typed without showing it.
func askSecret(cmd *cobra.Command, name, instead string) (string, error) {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", fmt.Errorf("%s is typed at a terminal, or comes from %s", name, instead)
	}
	fmt.Fprint(cmd.ErrOrStderr(), name+": ")
	typed, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(cmd.ErrOrStderr())
	return string(typed), err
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
	file, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	var from io.ReadCloser
	if once {
		_, err = file.Write(make([]byte, answerRoom))
		_, atStart := file.Seek(0, io.SeekStart)
		err = errors.Join(err, file.Sync(), atStart)
	}
	if err == nil {
		from, err = get()
	}
	if err != nil {
		return errors.Join(err, file.Close(), os.Remove(out))
	}
	defer from.Close()
	written, err := io.Copy(file, from)
	if once {
		err = errors.Join(err, file.Truncate(written))
	}
	return errors.Join(err, file.Close())
}
