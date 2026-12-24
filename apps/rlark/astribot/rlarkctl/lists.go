package rlarkctl

import (
	"context"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
)

// items are the rows of most lists: the answer itself, or its items or data.
func items(answer any) []any {
	if rows, ok := answer.([]any); ok {
		return rows
	}
	if rows, ok := lookup(answer, "items").([]any); ok {
		return rows
	}
	return rowsAt("data")(answer)
}

// rowsAt finds the rows of a list whose answer has them in a field of its own.
func rowsAt(field string) func(any) []any {
	return func(answer any) []any {
		rows, _ := lookup(answer, field).([]any)
		return rows
	}
}

// classesByName are the storage classes, which come as a map by name.
func classesByName(answer any) []any {
	byName, _ := lookup(answer, "data").(map[string]any)
	rows := make([]any, 0, len(byName))
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		class, _ := byName[name].(map[string]any)
		rows = append(rows, merge(class, map[string]any{"name": name}))
	}
	return rows
}

// filesAndFolders are a storage's listing: its folders are rows too.
func filesAndFolders(answer any) []any {
	rows := rowsAt("objects")(answer)
	for _, folder := range rowsAt("common_prefixes")(answer) {
		rows = append(rows, map[string]any{"key": folder})
	}
	return rows
}

// pageTokens are the fields in which a list's answer says that there is more, and the query's parameter that asks for
// it. The answer tells and not the endpoint: the Gateway answers one list from its database or from Kubernetes.
var pageTokens = []struct{ field, parameter string }{
	{"continue", "continue"},
	{"metadata.continue", "continue"},
	{"next", "last"},          // a registry's repositories and tags
	{"next_marker", "marker"}, // a storage's files
	{"nextCursor", "cursor"},  // the measured paths
}

// nextPage is the query's parameter, and its value, that gets the page after an answer of page rows, the last of the
// read ones so far; "" when it was the last page. What the database keeps has no token: its answer counts a total, and the offset is what was read.
func nextPage(answer any, page, read int) (parameter, value string) {
	if text(answer, "is_truncated") == "false" {
		return "", ""
	}
	for _, page := range pageTokens {
		if token := text(answer, page.field); token != "" {
			return page.parameter, token
		}
	}
	ofDatabase := lookup(answer, "kind") == nil
	if ofDatabase && page > 0 && number(answer, "total") > read {
		return "offset", strconv.Itoa(read)
	}
	return "", ""
}

// pages reads the rows of every page of a list. A caller who asks for a page gets that page.
func (c *client) pages(ctx context.Context, address string, query url.Values, rowsOf func(any) []any) ([]any, error) {
	asked := url.Values{}
	maps.Copy(asked, query)
	onePage := slices.ContainsFunc([]string{"limit", "offset", "cursor", "maxKeys"}, asked.Has)
	var rows []any
	for {
		answer, err := c.call(ctx, http.MethodGet, withQuery(address, asked), nil)
		if err != nil {
			return nil, err
		}
		page := rowsOf(answer)
		rows = append(rows, page...)
		parameter, value := nextPage(answer, len(page), len(rows))
		if onePage || parameter == "" {
			return rows, nil
		}
		asked.Set(parameter, value)
	}
}

// readList reads every page of a list as objects of the API.
func readList[T any](ctx context.Context, c *client, address string, query url.Values, rowsOf func(any) []any) ([]T, error) {
	rows, err := c.pages(ctx, address, query, rowsOf)
	if err != nil {
		return nil, err
	}
	return typed[[]T](rows)
}
