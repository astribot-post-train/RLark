package rlarkctl

import (
	"context"
	"net/http"
	"slices"
)

// operation is one request of the console's API as a command. The tables of operations_*.go are all of them; execute.go
// makes the cobra commands from them, and what takes more than one request is in composites (jobs.go, robots.go, …).
type operation struct {
	// use is "<group> <verb> <arg>…": <arg> fills {arg} of the path and the body, <arg...> (last) repeats the request
	// for each one, [arg...] are arguments that fill makes the body from.
	use, method, path string
	short             string
	// query are the query's parameters as flags.
	query []parameter
	// body is the request's body, with {arg}, {now} and {id} (a new id) in its texts.
	body string
	// fields are the body's fields as flags. An operation with fields takes a whole body with --data or --file too.
	fields []parameter
	// takesBody: the body is what --data or --file gives.
	takesBody bool
	// secrets are the body's fields that are read from --<field>-file; a required one without a file is typed at the
	// terminal without echo.
	secrets []parameter
	// fill makes the body from the arguments after the named ones.
	fill func([]string) (map[string]any, error)
	// sealed: the answer holds a secret, so it goes to the file --out names (0600) and never to the terminal unasked.
	sealed bool
	// raw: the answer is a file or a stream; it goes to --out, or as it comes.
	raw bool
	// Every operation that is not a GET asks first; unasked is why one does not.
	unasked string
	// note is what the question says besides what is done, to what and with which body.
	note string
	// private are the paths of the body's fields, besides the secrets, whose values the question does not show.
	private []string
	// allOf is the body's list of clusters that the server takes for all of them when it is empty: --all names them all.
	allOf string
	// columns make the answer a list ("NAME=path …", or * for its plain fields). --select of the group's other commands
	// names by the first column, and the first two are shown when they ask; only is a path every row has a value at.
	columns, only string
	// wait is how --wait follows what the request started.
	wait *waitFor
	// together: the targets are asked for all at once (a site's robots are set together), not one after another.
	together bool
}

// parameter is one flag of an operation: a parameter of the query or, by its path, a field of the body.
type parameter struct {
	path     string
	kind     fieldKind
	required bool
	// value is the default, unless ofNode takes it from the Node that the first argument names.
	value  string
	ofNode func(place) string
	// fromFile: the flag names a file with the value.
	fromFile bool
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

// waitFor reads a path ({arg}, {flag} and {.field} of the answer filled in) until field has one of done, or of failed.
type waitFor struct {
	path, field  string
	done, failed []string
	// fresh says that the object read is of what the request started: what was there before does not end the wait.
	fresh func(ctx context.Context, c *client, answer, object any) (bool, error)
}

const (
	crds     = "/api/v1/rlinf.io/v1alpha1/"
	nodes    = crds + "nodes"
	clusters = "/api/v1/clusters"

	// patched is of what is written as given, which can do what other commands do.
	patched = "It is written as given: it can stop work, or restart a machine."

	jobColumns     = "NAME=metadata.name DISPLAY=metadata.annotations[rlark.io/display-name] PHASE=status.phase SUSPENDED=spec.suspended BY=metadata.annotations[rlark.io/submitted-by] CREATED=metadata.creationTimestamp"
	nodeColumns    = "NAME=metadata.name DISPLAY=spec.displayName NAMESPACE=metadata.namespace PHASE=status.phase UNSCHEDULABLE=spec.unschedulable"
	robotColumns   = "NAME=metadata.name DISPLAY=spec.displayName MODEL=metadata.labels[rlark.io/robot-model] HOLDER=metadata.labels[rlark.io/robot-holder] POWER=metadata.labels[rlark.io/power-state] DESIRED=metadata.labels[rlark.io/power-desired] CLAIM=metadata.labels[rlark.io/robot-claim] NAMESPACE=metadata.namespace"
	clusterColumns = "ID=id NAME=name DISPLAY=displayName TYPE=clusterType PHASE=phase NODES=totalNodes READY=readyNodes JOBS=runningJobs NAMESPACE=agentNamespace"
	opColumns      = "NAME=metadata.name ACTION=spec.action NODE=spec.nodeName PHASE=status.phase STAGE=status.stage CREATED=metadata.creationTimestamp"
)

var (
	jobSettled    = &waitFor{path: crds + "jobs/{name}", field: "status.phase", done: []string{"Running", "Succeeded"}, failed: []string{"Failed", "Stopped"}, fresh: ofGeneration}
	jobStopped    = &waitFor{path: crds + "jobs/{name}", field: "status.phase", done: []string{"Stopped", "Succeeded", "Failed"}, fresh: ofGeneration}
	jobRestarted  = &waitFor{path: crds + "jobs/{name}", field: "status.phase", done: jobSettled.done, failed: jobSettled.failed, fresh: ofRestart}
	nodeOpDone    = []string{"Succeeded"}
	nodeOpBad     = []string{"Failed", "Blocked"}
	provisioned   = &waitFor{path: "/api/v1/cluster-provisions/{.data.metadata.name}", field: "data.status.phase", done: nodeOpDone, failed: []string{"Failed"}}
	reprovisioned = &waitFor{path: provisioned.path, field: provisioned.field, done: nodeOpDone, failed: provisioned.failed, fresh: writtenSince}
	joined        = &waitFor{path: "/api/v1/station/node-joins/{.data.metadata.name}", field: "data.status.phase", done: nodeOpDone, failed: []string{"Failed"}}
	rejoined      = &waitFor{path: joined.path, field: joined.field, done: nodeOpDone, failed: joined.failed, fresh: writtenSince}
)

// groups are the commands' groups, as the console's pages and the resources behind them.
var groups = []struct{ name, short string }{
	{"job", "Jobs"}, {"task", "Tasks of Jobs"}, {"workflow", "Workflows"}, {"pod", "Workers (Pods) of Jobs"},
	{"node", "Nodes"}, {"robot", "Robots: their Nodes' power, holder, claim, cameras"}, {"station", "Site node records"},
	{"cluster", "Clusters"}, {"provision", "Making a new cluster from its first machine"}, {"machine", "Machines found on the sites' networks, and their joining"},
	{"admission", "Join codes"}, {"join", "Joins over SSH"}, {"nodeclass", "Machine classes: passwords and naming"}, {"robotmodel", "Robot models"},
	{"network", "The site network: discovery, scans, public hubs"}, {"addon", "Add-ons"}, {"upgrade", "Agent upgrades"},
	{"registry", "Image registries"}, {"image", "Images in use"}, {"storage", "Storage classes and their files"}, {"domain", "Network domains"},
	{"certificate", "Agent certificates"}, {"sshkey", "SSH public keys"}, {"secret", "Job secrets"}, {"serviceaccount", "Service accounts"},
	{"user", "Console users, sessions and the audit log"}, {"tenant", "Tenants and the Gateway's users"}, {"systemconfig", "System settings"},
}

// resource is a kind of the API's objects that takes the usual requests.
type resource struct {
	group, columns, note, createNote string
	query                            []parameter
	noCreate                         bool
	createWait                       *waitFor
}

var resources = []resource{
	{group: "job", note: "The Job and its record go.", createNote: "An archived job of the same name is replaced.",
		createWait: &waitFor{path: crds + "jobs/{.metadata.name}", field: "status.phase", done: jobSettled.done, failed: jobSettled.failed, fresh: ofGeneration}},
	{group: "task", query: required("namespace"), note: "Its workers end.",
		columns: "NAME=metadata.name NAMESPACE=metadata.namespace JOB=metadata.labels[rlinf.io/job] PHASE=status.phase NODE=status.observedNode"},
	{group: "workflow", note: "The Workflow and its Jobs go.", createNote: "An archived workflow of the same name is replaced.",
		columns: "NAME=metadata.name PHASE=status.phase SUSPENDED=spec.suspended CREATED=metadata.creationTimestamp"},
	{group: "domain", note: "Jobs can no longer use it.", noCreate: true,
		columns: "NAME=metadata.name CIDR=spec.cidr PHASE=status.phase CREATED=metadata.creationTimestamp"},
}

func (r resource) operations() []operation {
	path := crds + r.group + "s"
	one := path + "/{name}"
	var ops []operation
	if r.columns != "" {
		ops = append(ops, operation{use: r.group + " list", method: http.MethodGet, path: path, short: "List " + r.group + "s",
			query: optional("namespace", "labelSelector", "fieldSelector", "limit"), columns: r.columns})
	}
	ops = append(ops,
		operation{use: r.group + " get <name>", method: http.MethodGet, path: one, short: "Read a " + r.group, query: r.query},
		operation{use: r.group + " replace <name>", method: http.MethodPut, path: one, short: "Replace a " + r.group + " (--file, of get -o json)", query: r.query,
			takesBody: true, note: "The stored " + r.group + " becomes the file's."},
		operation{use: r.group + " patch <name...>", method: http.MethodPatch, path: one, short: "Patch a " + r.group + " (--data, a merge patch)", query: r.query,
			takesBody: true, note: patched},
		operation{use: r.group + " delete <name...>", method: http.MethodDelete, path: one, short: "Delete a " + r.group, query: r.query, note: r.note})
	if !r.noCreate {
		ops = append(ops, operation{use: r.group + " create", method: http.MethodPost, path: path, short: "Create a " + r.group + " (--file)", query: r.query,
			takesBody: true, note: r.createNote, wait: r.createWait})
	}
	return ops
}

// operations are the tables' and those of every resource.
func operations() []operation {
	ops := slices.Concat(jobOperations, nodeOperations, robotOperations, machineOperations, clusterOperations, storageOperations, accountOperations)
	for _, r := range resources {
		ops = append(ops, r.operations()...)
	}
	return ops
}
