package rlarkctl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

var wordStart = regexp.MustCompile(`([a-z0-9])([A-Z])`)

func (p parameter) flag() string {
	parts := segments(p.path)
	name := wordStart.ReplaceAllString(parts[len(parts)-1], "$1-$2")
	return strings.ToLower(strings.ReplaceAll(name, "_", "-"))
}

// fileFlag is a secret's flag: it names a file with the value.
func (p parameter) fileFlag() string { return p.flag() + "-file" }

// commandFlags are the flags of an operation's command: values are those of its query, body fields and secrets by flag.
type commandFlags struct {
	values          map[string]*string
	data, file, out string
	all, follow     bool
	timeout         time.Duration
}

// value is a flag's; "" of a flag the operation does not have.
func (f *commandFlags) value(flag string) string {
	if value, ok := f.values[flag]; ok {
		return *value
	}
	return ""
}

func defineFlags(cmd *cobra.Command, op operation) *commandFlags {
	f := &commandFlags{values: map[string]*string{}}
	define := func(p parameter, usage string) {
		if p.ofNode != nil {
			usage += " (default: the Node's)"
		}
		f.values[p.flag()] = cmd.Flags().String(p.flag(), p.value, usage)
	}
	for _, p := range op.query {
		define(p, "Query parameter "+p.path)
		if p.required {
			_ = cmd.MarkFlagRequired(p.flag())
		}
	}
	for _, p := range op.body.fields {
		define(p, fieldUsage(p))
	}
	for _, p := range op.body.secrets {
		usage := "A file with " + p.path
		if p.required {
			usage += " (else it is asked for at the terminal)"
		}
		f.values[p.fileFlag()] = cmd.Flags().String(p.fileFlag(), "", usage)
	}
	f.defineShared(cmd, op)
	return f
}

func fieldUsage(p parameter) string {
	usage := "Body field " + p.path
	switch p.kind {
	case listField:
		usage += " (a,b,…)"
	case mapField:
		usage += " (key=value,…)"
	case numberField, boolField:
		usage += " (" + string(p.kind) + ")"
	}
	if p.required {
		usage += ", required here or in the body"
	}
	return usage
}

// defineShared defines the flags that operations of one kind share: the whole body, where the answer goes, every
// cluster, and the waiting.
func (f *commandFlags) defineShared(cmd *cobra.Command, op operation) {
	flags := cmd.Flags()
	if op.body.fields != nil || op.body.whole {
		flags.StringVarP(&f.data, "data", "d", "", "The body, JSON or YAML; the flags' fields are put into it")
		flags.StringVarP(&f.file, "file", "f", "", "A file with the body, JSON or YAML (-: standard input)")
		cmd.MarkFlagsMutuallyExclusive("data", "file")
	}
	if op.body.whole {
		cmd.MarkFlagsOneRequired("data", "file")
	}
	if op.answer.kind == sealedAnswer || op.answer.kind == rawAnswer {
		flags.StringVar(&f.out, "out", "", "The file the answer goes to (-: the terminal)")
	}
	if op.answer.kind == sealedAnswer {
		_ = cmd.MarkFlagRequired("out")
	}
	if op.body.everyCluster != "" {
		flags.BoolVar(&f.all, "all", false, "Every cluster there is, instead of naming them")
	}
	if op.wait != nil {
		flags.BoolVar(&f.follow, "wait", false, "Wait until it is done")
		flags.DurationVar(&f.timeout, "timeout", 30*time.Minute, "How long to wait")
	}
}

// givenBody is what the command line gives of the body: --data or --file, with what form's filling makes of the
// arguments, the fields' flags and the secrets put into it.
func (f *commandFlags) givenBody(cmd *cobra.Command, c *client, form bodyForm, arguments []string) (map[string]any, error) {
	body, err := readBody(cmd, f.data, f.file)
	if err != nil {
		return nil, err
	}
	if form.filling != nil {
		filled, err := form.filling.body(arguments)
		if err != nil {
			return nil, err
		}
		body = merge(body, filled)
	}
	if body, err = f.putFields(cmd, form.fields, body); err != nil {
		return nil, err
	}
	if body, err = f.putSecrets(cmd, form.secrets, body); err != nil {
		return nil, err
	}
	if form.everyCluster == "" {
		return body, nil
	}
	return c.everyCluster(cmd.Context(), body, form.everyCluster, f.all)
}

// putFields puts the fields' flags into the body. A default gives way to what the body has already.
func (f *commandFlags) putFields(cmd *cobra.Command, fields []parameter, body map[string]any) (map[string]any, error) {
	for _, p := range fields {
		given := f.value(p.flag())
		isDefault := given != "" && lookup(body, p.path) == nil
		if cmd.Flags().Changed(p.flag()) || isDefault {
			value, err := fieldValue(p.kind, given)
			if err != nil {
				return nil, fmt.Errorf("--%s: %w", p.flag(), err)
			}
			body = put(body, p.path, value)
		}
		if p.required && lookup(body, p.path) == nil {
			return nil, fmt.Errorf("--%s is required", p.flag())
		}
	}
	return body, nil
}

// putSecrets puts in the secrets that the body does not have.
func (f *commandFlags) putSecrets(cmd *cobra.Command, secrets []parameter, body map[string]any) (map[string]any, error) {
	for _, p := range secrets {
		if lookup(body, p.path) != nil {
			continue
		}
		value, err := readSecret(cmd, p, f.value(p.fileFlag()))
		if err != nil {
			return nil, err
		}
		if value != "" {
			body = put(body, p.path, value)
		}
	}
	return body, nil
}

// disagreement is a field of what the command itself sends (an id it makes up excepted) that body has otherwise: the
// object asked about would not be the one acted on.
func disagreement(own, body map[string]any, arguments map[string]string) string {
	for key, value := range own {
		given, isGiven := body[key]
		if text, _ := value.(string); !isGiven || strings.Contains(text, "{id}") {
			continue
		}
		inner, isObject := value.(map[string]any)
		if !isObject {
			if given != fillTexts(value, arguments) {
				return key
			}
			continue
		}
		object, ok := given.(map[string]any)
		if !ok {
			return key
		}
		if field := disagreement(inner, object, arguments); field != "" {
			return key + "." + field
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
	known, err := c.knownClusters(ctx)
	if err != nil {
		return nil, err
	}
	if len(known) == 0 {
		return nil, errors.New("there are no clusters")
	}
	for _, one := range known {
		named = append(named, one.ID)
	}
	return put(body, path, named), nil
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

func fieldValue(kind fieldKind, value string) (any, error) {
	switch kind {
	case numberField:
		if _, err := strconv.ParseFloat(value, 64); err != nil {
			return nil, err
		}
		return json.Number(value), nil
	case boolField:
		return strconv.ParseBool(value)
	case listField:
		list := []any{}
		for _, part := range strings.Split(value, ",") {
			if part != "" {
				list = append(list, part)
			}
		}
		return list, nil
	case mapField:
		return keyValues(value)
	}
	return value, nil
}

// keyValues reads key=value,… or a JSON object.
func keyValues(value string) (map[string]any, error) {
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
