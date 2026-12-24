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

// matching are the rows that match.
func matching[T any](rows []T, matches func(T) bool) []T {
	found := []T{}
	for _, row := range rows {
		if matches(row) {
			found = append(found, row)
		}
	}
	return found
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
	byName, _ := lookup(answer, "data").(object)
	rows := make([]any, 0, len(byName))
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		class, _ := byName[name].(object)
		rows = append(rows, merge(class, object{"name": name}))
	}
	return rows
}

// filesAndFolders are a storage's listing: its folders are rows too.
func filesAndFolders(answer any) []any {
	rows := rowsAt("objects")(answer)
	for _, folder := range rowsAt("common_prefixes")(answer) {
		rows = append(rows, object{"key": folder})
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

// nextPage is the query's parameter and its value for the page after answer; "" when that was the last one. page is how
// many rows answer has, read how many all pages had so far. An answer of the database has a total in place of a token.
func nextPage(answer any, page, read int) (parameter, value string) {
	for _, next := range pageTokens {
		if token := text(answer, next.field); token != "" {
			return next.parameter, token
		}
	}
	ofDatabase := lookup(answer, "kind") == nil
	total, _ := strconv.Atoi(text(answer, "total"))
	if ofDatabase && page > 0 && total > read {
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
