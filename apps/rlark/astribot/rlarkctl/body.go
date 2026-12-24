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
	if p.fromFile {
		name += "-file"
	}
	return strings.ToLower(strings.ReplaceAll(name, "_", "-"))
}

// commandFlags are the flags of an operation's command: values are those of its query, body fields and secrets by flag.
type commandFlags struct {
	secretFlags     []parameter
	values          map[string]*string
	data, file, out string
	all, follow     bool
	timeout         time.Duration
}

// given is a flag's value; "" of a flag the operation does not have.
func (f *commandFlags) given(flag string) string {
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
	for _, p := range op.fields {
		define(p, fieldUsage(p))
	}
	for _, p := range op.secrets {
		p.fromFile = true
		f.secretFlags = append(f.secretFlags, p)
		usage := "A file with " + p.path
		if p.required {
			usage += " (else it is asked for at the terminal)"
		}
		define(p, usage)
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
	if op.fields != nil || op.takesBody {
		flags.StringVarP(&f.data, "data", "d", "", "The body, JSON or YAML; the flags' fields are put into it")
		flags.StringVarP(&f.file, "file", "f", "", "A file with the body, JSON or YAML (-: standard input)")
		cmd.MarkFlagsMutuallyExclusive("data", "file")
	}
	if op.takesBody {
		cmd.MarkFlagsOneRequired("data", "file")
	}
	if op.sealed || op.raw {
		flags.StringVar(&f.out, "out", "", "The file the answer goes to (-: the terminal)")
	}
	if op.sealed {
		_ = cmd.MarkFlagRequired("out")
	}
	if op.allOf != "" {
		flags.BoolVar(&f.all, "all", false, "Every cluster there is, instead of naming them")
	}
	if op.wait != nil {
		flags.BoolVar(&f.follow, "wait", false, "Wait until it is done")
		flags.DurationVar(&f.timeout, "timeout", 30*time.Minute, "How long to wait")
	}
}

// body is what the command sends: --data or --file, with what fill makes of filling, the fields' flags and the
// secrets put into it.
func (f *commandFlags) body(cmd *cobra.Command, c *client, op operation, filling []string) (map[string]any, error) {
	body, err := readBody(cmd, f.data, f.file)
	if err != nil {
		return nil, err
	}
	if op.fill != nil {
		filled, err := op.fill(filling)
		if err != nil {
			return nil, err
		}
		body = merge(body, filled)
	}
	if body, err = f.putFields(cmd, op.fields, body); err != nil {
		return nil, err
	}
	if body, err = f.putSecrets(cmd, body); err != nil {
		return nil, err
	}
	if op.allOf == "" {
		return body, nil
	}
	return c.everyCluster(cmd.Context(), body, op.allOf, f.all)
}

// putFields puts the fields' flags into the body. A default gives way to what the body has already.
func (f *commandFlags) putFields(cmd *cobra.Command, fields []parameter, body map[string]any) (map[string]any, error) {
	for _, p := range fields {
		given := f.given(p.flag())
		if cmd.Flags().Changed(p.flag()) || given != "" && lookup(body, p.path) == nil {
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
func (f *commandFlags) putSecrets(cmd *cobra.Command, body map[string]any) (map[string]any, error) {
	for _, p := range f.secretFlags {
		if lookup(body, p.path) != nil {
			continue
		}
		value, err := readSecret(cmd, p, f.given(p.flag()))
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
	rows, err := c.rows(ctx, clusters)
	if err == nil && len(rows) == 0 {
		err = errors.New("there are no clusters")
	}
	for _, row := range rows {
		named = append(named, text(row, "id"))
	}
	return put(body, path, named), err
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
