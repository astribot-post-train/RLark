package rlarkctl

import (
	"context"
	"net/http"
	"slices"
)

// group is a group of commands, as the console's pages and the resources behind them.
type group struct {
	name, short string
	operations  []operation
}

// groups are all of them, by the tables of operations_*.go.
func groups() []group {
	return slices.Concat(jobGroups, nodeGroups, robotGroups, machineGroups, clusterGroups, storageGroups, accountGroups)
}

// list is the group's list, whose rows --select of its other commands picks from.
func (g group) list() operation {
	at := slices.IndexFunc(g.operations, func(op operation) bool { return op.verb == "list" })
	if at < 0 {
		return operation{}
	}
	return g.operations[at]
}

// operation is one request of the console's API as a command. execute.go makes the cobra commands from them, and what
// takes more than one request is in composites (jobs.go, robots.go, …).
type operation struct {
	verb         string
	arguments    arguments
	method, path string
	short        string
	// query are the query's parameters as flags.
	query  []parameter
	body   bodyForm
	answer answerForm
	// Every operation that is not a GET asks first; unasked is why one does not.
	unasked string
	// note is what the question says besides what is done, to what and with which body.
	note string
	// wait is how --wait follows what the request started.
	wait *waitFor
	// together: the targets are asked for all at once (a site's robots are set together), not one after another.
	together bool
}

// arguments are the names a command line fills into {name} of the path and the body. With each, the last one takes
// several values, and the request is repeated for each of them.
type arguments struct {
	names []string
	each  bool
}

func takes(names ...string) arguments     { return arguments{names: names} }
func takesEach(names ...string) arguments { return arguments{names: names, each: true} }

// bodyForm is how a request's body is made.
type bodyForm struct {
	// template is what the command itself sends, with {argument}, {now} and {id} (a new id) in its texts.
	template string
	// fields are the body's fields as flags. An operation with fields takes a whole body with --data or --file too.
	fields []parameter
	// whole: the body is what --data or --file gives.
	whole bool
	// secrets are the fields that are read from --<field>-file; a required one without a file is typed at the terminal
	// without echo.
	secrets []parameter
	// filling makes the body from the arguments after the named ones.
	filling *filling
	// everyCluster is the list of clusters that the server takes for all of them when it is empty: --all names them all.
	everyCluster string
	// private are the paths of the fields, besides the secrets, whose values the question does not show.
	private []string
}

// answerForm is what an operation answers with.
type answerForm struct {
	kind answerKind
	// columns are a list's; without any, the plain fields of its first row are. --select of the group's other commands
	// names by the first column, and the first two are shown when they ask.
	columns []column
	// only is a path every row of the list has a value at.
	only string
	// rows finds the rows in a list's answer.
	rows func(answer any) []any
}

type answerKind int

const (
	objectAnswer answerKind = iota
	listAnswer
	// rawAnswer is a file or a stream; it goes to --out, or as it comes.
	rawAnswer
	// sealedAnswer holds a secret, so it goes to the file --out names (0600) and never to the terminal unasked.
	sealedAnswer
)

func listOf(columns []column) answerForm {
	return answerForm{kind: listAnswer, columns: columns, rows: items}
}

// column is a list's column: its heading and the path of its cells.
type column struct{ name, path string }

// parameter is one flag of an operation: a parameter of the query or, by its path, a field of the body.
type parameter struct {
	path     string
	kind     fieldKind
	required bool
	// value is the default, unless ofNode takes it from the Node that the first argument names.
	value  string
	ofNode func(place) string
}

// fieldKind is how a flag's text is read into the body: as text unless it is one of these.
type fieldKind string

const (
	numberField fieldKind = "number"
	boolField   fieldKind = "bool"
	listField   fieldKind = "list"
	mapField    fieldKind = "map"
)

var (
	nodeNamespace   = parameter{path: "namespace", ofNode: func(p place) string { return p.namespace }}
	nodeCluster     = parameter{path: "cluster_id", ofNode: func(p place) string { return p.cluster }}
	nodeUID         = parameter{path: "node_uid", ofNode: func(p place) string { return p.uid }}
	inNodeNamespace = []parameter{nodeNamespace}
)

func optional(paths ...string) []parameter {
	list := make([]parameter, len(paths))
	for i, path := range paths {
		list[i].path = path
	}
	return list
}

func required(paths ...string) []parameter {
	list := optional(paths...)
	for i := range list {
		list[i].required = true
	}
	return list
}

// waitFor reads a path ({argument}, {flag} and {.field} of the answer filled in) until field has one of done, or of
// failed.
type waitFor struct {
	path, field  string
	done, failed []string
	// fresh says that the object read is of what the request started: what was there before does not end the wait.
	fresh func(ctx context.Context, c *client, answer, object any) (bool, error)
}

var (
	succeeded    = []string{"Succeeded"}
	nodeOpFailed = []string{"Failed", "Blocked"}
)

const (
	crds     = "/api/v1/rlinf.io/v1alpha1/"
	nodes    = crds + "nodes"
	clusters = "/api/v1/clusters"

	// patched is of what is written as given, which can do what other commands do.
	patched = "It is written as given: it can stop work, or restart a machine."
)

// resource is a kind of the API's objects that takes the usual requests.
type resource struct {
	name, note, createNote string
	columns                []column
	query                  []parameter
	noCreate               bool
	createWait             *waitFor
}

func (r resource) operations() []operation {
	path := crds + r.name + "s"
	one := path + "/{name}"
	ops := []operation{
		{verb: "get", arguments: takes("name"), method: http.MethodGet, path: one, short: "Read a " + r.name, query: r.query},
		{verb: "replace", arguments: takes("name"), method: http.MethodPut, path: one,
			short: "Replace a " + r.name + " (--file, of get -o json)", query: r.query,
			body: bodyForm{whole: true}, note: "The stored " + r.name + " becomes the file's."},
		{verb: "patch", arguments: takesEach("name"), method: http.MethodPatch, path: one,
			short: "Patch a " + r.name + " (--data, a merge patch)", query: r.query, body: bodyForm{whole: true}, note: patched},
		{verb: "delete", arguments: takesEach("name"), method: http.MethodDelete, path: one,
			short: "Delete a " + r.name, query: r.query, note: r.note},
	}
	if r.columns != nil {
		ops = append(ops, operation{verb: "list", method: http.MethodGet, path: path, short: "List " + r.name + "s",
			query: optional("namespace", "labelSelector", "fieldSelector", "limit"), answer: listOf(r.columns)})
	}
	if !r.noCreate {
		ops = append(ops, operation{verb: "create", method: http.MethodPost, path: path, short: "Create a " + r.name + " (--file)",
			query: r.query, body: bodyForm{whole: true}, note: r.createNote, wait: r.createWait})
	}
	return ops
}
