package rlarkctl

import (
	"context"
	"net/http"
	"net/url"
	"slices"

	"github.com/spf13/cobra"
)

// group is a group of commands, as the console's pages and the resources behind them.
type group struct {
	name, short string
	operations  []operation
	composites  []composite
}

// composite makes a command that takes more than one request, or none of the table's kind; list is its group's.
type composite func(o *options, list operation) *cobra.Command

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

// arguments are the names a command line fills into {name} of the path, and the body's own function gets. With each,
// the last one takes several values, and the request is repeated for each of them.
type arguments struct {
	names []string
	each  bool
}

func takes(names ...string) arguments     { return arguments{names: names} }
func takesEach(names ...string) arguments { return arguments{names: names, each: true} }

// bodyForm is how a request's body is made.
type bodyForm struct {
	// own is what the command itself sends, by its arguments.
	own func(args []string) object
	// id is a field that gets a new id for every request, unless the body has it.
	id idField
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

type object = map[string]any

// always is a body that no argument changes.
func always(body object) func([]string) object {
	return func([]string) object { return body }
}

// idField is a field of a body and what its new ids begin with.
type idField struct{ name, prefix string }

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

// listAt is a list whose answer has the rows in a field of its own.
func listAt(field string, columns []column) answerForm {
	return answerForm{kind: listAnswer, columns: columns, rows: rowsAt(field)}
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

// waitFor is how the object that a request started is waited for: it is read at path until it ends.
type waitFor struct {
	path func(started) string
	ending
	// current says that the object read is of what the request started: what was there before does not end the wait.
	current func(ctx context.Context, c *client, answered record, answer any) (bool, error)
}

// ending is where a wait ends: the object's field has one of done, or of failed.
type ending struct {
	field        string
	done, failed []string
}

// started is a request that was answered: its arguments, what the command line gave of its body, and the object answered.
type started struct {
	args     []string
	given    object
	answered record
}

// answeredIn is the wait path of the object answered, in its collection.
func answeredIn(collection string) func(started) string {
	return func(s started) string { return collection + "/" + url.PathEscape(s.answered.Name) }
}

var succeeded = []string{"Succeeded"}

const (
	crds     = "/api/v1/rlinf.io/v1alpha1/"
	nodes    = crds + "nodes"
	clusters = "/api/v1/clusters"
	// nodeOperations are the joins and removals of nodes.
	nodeOperations = "/api/v1/station/node-operations"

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

// wholeObject reads and writes the object at a path as it is stored.
func wholeObject(kind, path string, query []parameter, replaceNote string) []operation {
	return []operation{
		{verb: "get", arguments: takes("name"), method: http.MethodGet, path: path, short: "Read a " + kind, query: query},
		{verb: "replace", arguments: takes("name"), method: http.MethodPut, path: path,
			short: "Replace a " + kind + " (--file, of get -o json)", query: query, body: bodyForm{whole: true}, note: replaceNote},
		{verb: "patch", arguments: takesEach("name"), method: http.MethodPatch, path: path,
			short: "Patch a " + kind + " (--data, a merge patch)", query: query, body: bodyForm{whole: true}, note: patched},
	}
}

func (r resource) operations() []operation {
	path := crds + r.name + "s"
	ops := append(wholeObject(r.name, path+"/{name}", r.query, "The stored "+r.name+" becomes the file's."),
		operation{verb: "delete", arguments: takesEach("name"), method: http.MethodDelete, path: path + "/{name}",
			short: "Delete a " + r.name, query: r.query, note: r.note})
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
