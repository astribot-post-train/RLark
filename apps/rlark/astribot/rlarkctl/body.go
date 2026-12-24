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

// disagreement is a field of what the command itself sends that body has otherwise: the object asked about would not be
// the one acted on.
func disagreement(own, body object) string {
	for key, value := range own {
		given, isGiven := body[key]
		if !isGiven {
			continue
		}
		inner, isObject := value.(object)
		if !isObject {
			if given != value {
				return key
			}
			continue
		}
		givenInner, ok := given.(object)
		if !ok {
			return key
		}
		if field := disagreement(inner, givenInner); field != "" {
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
