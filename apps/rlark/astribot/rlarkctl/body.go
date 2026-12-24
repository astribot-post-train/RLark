package rlarkctl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

// givenBody is what the command line gives of the body: --data or --file, with what form's filling makes of the
// arguments, the fields' flags and the secrets put into it.
func (f *commandFlags) givenBody(cmd *cobra.Command, c *client, form bodyForm, arguments []string) (object, error) {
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
func (f *commandFlags) putFields(cmd *cobra.Command, fields []parameter, body object) (object, error) {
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
func (f *commandFlags) putSecrets(cmd *cobra.Command, secrets []parameter, body object) (object, error) {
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

// conflictingField is the path of a field that the command itself sends and to which body gives another value; "" when
// there is none. With one, the object acted on would not be the one asked about.
func conflictingField(own, body object) string {
	for key, value := range own {
		given, isGiven := body[key]
		inner, isObject := value.(object)
		givenInner, givenObject := given.(object)
		switch {
		case !isGiven:
		case isObject && givenObject:
			if field := conflictingField(inner, givenInner); field != "" {
				return key + "." + field
			}
		case isObject, given != value:
			return key
		}
	}
	return ""
}

// everyCluster never sends an empty list of clusters, which the server takes for all of them: with all it names each
// cluster there is, so that the question shows them.
func (c *client) everyCluster(ctx context.Context, body object, path string, all bool) (object, error) {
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

// merge puts over's members into base, object by object.
func merge(base, over object) object {
	if base == nil {
		return over
	}
	merged := maps.Clone(base)
	for key, value := range over {
		inner, isObject := value.(object)
		into, both := merged[key].(object)
		if isObject && both {
			value = merge(into, inner)
		}
		merged[key] = value
	}
	return merged
}

func put(body object, path string, value any) object {
	parts := segments(path)
	for _, part := range slices.Backward(parts) {
		value = object{part: value}
	}
	return merge(body, value.(object))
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
func keyValues(value string) (object, error) {
	set := object{}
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
