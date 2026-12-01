package rlarkctl

import (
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
	byGroup["robot"].AddCommand(o.robotPower(lists["robot"]), o.robotHolder("takeover", "rlark", lists["robot"]),
		o.robotHolder("return", "vendor", lists["robot"]), o.robotReboot())
	byGroup["network"].AddCommand(o.networkRelay(), o.networkDiscovery())
	byGroup["addon"].AddCommand(o.addonConfigure())
	byGroup["storage"].AddCommand(o.storageUpload(), o.storageDownload())
	byGroup["sshkey"].AddCommand(o.sshKeyDelete())
	byGroup["user"].AddCommand(o.userDisabled("disable", true), o.userDisabled("enable", false))
	for _, cmd := range []*cobra.Command{loginCommand(&o.target), logoutCommand(), o.apiCommand(), o.waitCommand()} {
		commands = append(commands, cmd)
	}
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
	var answer string
	if _, _ = fmt.Scanln(&answer); answer != "yes" {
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

// place is the Node a command names: the query's @namespace, @cluster and @uid.
func (c *client) place(ctx context.Context, name string) (map[string]string, error) {
	answer, err := c.list(ctx, nodes, nil)
	if err != nil {
		return nil, err
	}
	rows, _ := items(answer)
	rows, _ = selected(rows, []string{"metadata.name=" + name})
	if len(rows) != 1 {
		var namespaces []string
		for _, row := range rows {
			namespaces = append(namespaces, text(row, "metadata.namespace"))
		}
		return nil, fmt.Errorf("%d Nodes are named %s %v: give --namespace or --cluster-id", len(rows), name, namespaces)
	}
	namespace := text(rows[0], "metadata.namespace")
	clusters, err := c.list(ctx, "/api/v1/clusters", nil)
	if err != nil {
		return nil, err
	}
	place := map[string]string{"@namespace": namespace, "@uid": text(rows[0], "status.kubernetesNodeUID")}
	rows, _ = items(clusters)
	for _, row := range rows {
		if text(row, "agentNamespace") == namespace {
			place["@cluster"] = text(row, "id")
		}
	}
	return place, nil
}

// nodePath is a Node's path, with the namespace it is in.
func (c *client) nodePath(ctx context.Context, name, below string) (string, error) {
	place, err := c.place(ctx, name)
	return withQuery(nodes+"/"+url.PathEscape(name)+below, url.Values{"namespace": {place["@namespace"]}}), err
}

// names are the arguments, or with --select the first column of the rows of list it selects.
func (o *options) names(ctx context.Context, c *client, list operation, query url.Values, args []string) ([]string, error) {
	if len(o.selects) == 0 {
		if len(args) == 0 {
			return nil, errors.New("name what to act on, or --select it")
		}
		return args, nil
	}
	if len(args) > 0 {
		return nil, errors.New("names or --select, not both")
	}
	rows, err := o.rows(ctx, c, list, query)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, errors.New("--select selects nothing")
	}
	_, path, _ := strings.Cut(strings.Fields(list.columns)[0], "=")
	var names []string
	for _, row := range rows {
		names = append(names, text(row, path))
	}
	return names, nil
}

func (o *options) rows(ctx context.Context, c *client, list operation, query url.Values) ([]any, error) {
	answer, err := c.list(ctx, list.path, query)
	if err != nil {
		return nil, err
	}
	rows, _ := items(answer)
	selects := o.selects
	if list.only != "" {
		selects = append([]string{list.only}, selects...)
	}
	return selected(rows, selects)
}

func (o *options) selectFlag(cmd *cobra.Command) {
	cmd.Flags().StringArrayVar(&o.selects, "select", nil, "Only those of the group's list where <path>=<value>, <path>!=<value> or <path>~<part> (repeatable, all hold)")
}

// command is an operation as a cobra command; list is its group's.
func (o *options) command(op, list operation) *cobra.Command {
	words := strings.Fields(op.use)
	_, use, _ := strings.Cut(op.use, " ")
	cmd := &cobra.Command{Use: use, Short: op.short, Long: op.short + ".\n\n" + op.method + " " + op.path}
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
		body, err := readBody(data, file, cmd.InOrStdin())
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
		// One set of arguments for each request.
		var requests [][]string
		if many {
			// The list is asked for with what the two have in common, such as the cluster.
			listed := url.Values{}
			for _, p := range parameters(list.query) {
				if value, ok := values[p.flag()]; ok && *value != "" && strings.Contains(op.query, p.path) {
					listed.Set(p.path, *value)
				}
			}
			targets, err := o.names(ctx, c, list, listed, args[len(named)-1:])
			if err != nil {
				return err
			}
			for _, target := range targets {
				requests = append(requests, append(slices.Clone(args[:max(len(named)-1, 0)]), target))
			}
		} else {
			requests = [][]string{args}
		}
		if op.danger != "" {
			what := op.short
			for _, request := range requests {
				what += "\n  " + strings.Join(append(words[:2:2], request...), " ")
			}
			if err := o.confirm(cmd, what+"\n"+op.danger); err != nil {
				return err
			}
		}
		var failed error
		for _, request := range requests {
			arguments := map[string]string{"now": time.Now().UTC().Format(time.RFC3339), "id": uuid.NewString()}
			for i, name := range named {
				arguments[name] = request[i]
			}
			err := o.request(cmd, c, op, arguments, query, values, body, out, follow, timeout)
			if err != nil && len(requests) > 1 {
				err = fmt.Errorf("%s: %w", request[len(request)-1], err)
			}
			failed = errors.Join(failed, err)
		}
		return failed
	}
	return cmd
}

func secretUsage(required bool) string {
	if required {
		return " (else it is asked for at the terminal)"
	}
	return ""
}

// request does an operation once.
func (o *options) request(cmd *cobra.Command, c *client, op operation, arguments map[string]string, query []parameter, values map[string]*string, body map[string]any, out string, follow bool, timeout time.Duration) error {
	ctx := cmd.Context()
	address := fillPath(op.path, func(name string) string { return arguments[name] })
	parameters := url.Values{}
	var place map[string]string
	for _, p := range query {
		value := *values[p.flag()]
		if value == "" && strings.HasPrefix(p.value, "@") {
			if place == nil {
				var err error
				if place, err = c.place(ctx, arguments["name"]); err != nil {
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
		response, err := c.send(ctx, op.method, withQuery(address, parameters), "", nil)
		if err != nil {
			return err
		}
		defer response.Body.Close()
		return writeOut(cmd, out, response.Body)
	}
	answer, err := c.call(ctx, op.method, withQuery(address, parameters), sent)
	if err != nil {
		return err
	}
	if op.sealed {
		data, err := json.MarshalIndent(answer, "", "  ")
		if err != nil {
			return err
		}
		return writeOut(cmd, out, strings.NewReader(string(data)+"\n"))
	}
	if err := o.printAnswer(cmd, op, answer); err != nil || !follow {
		return err
	}
	path := fillPath(op.wait.path, func(name string) string {
		if field, ok := strings.CutPrefix(name, "."); ok {
			return text(answer, field)
		}
		return firstOf(arguments[name], text(body, name))
	})
	return c.follow(cmd, *op.wait, path, answer, timeout)
}

func (o *options) printList(cmd *cobra.Command, c *client, op operation, address string, query url.Values) error {
	op.path = address
	rows, err := o.rows(cmd.Context(), c, op, query)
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

func readBody(data, file string, stdin io.Reader) (map[string]any, error) {
	if data == "" && file == "" {
		return nil, nil
	}
	raw := []byte(data)
	var err error
	if file == "-" {
		raw, err = io.ReadAll(stdin)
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

// writeOut writes to a new file only its owner reads, or with - or nothing to the output.
func writeOut(cmd *cobra.Command, out string, from io.Reader) error {
	if out == "" || out == "-" {
		_, err := io.Copy(cmd.OutOrStdout(), from)
		return err
	}
	file, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(file, from)
	return errors.Join(err, file.Close())
}
