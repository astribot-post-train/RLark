package rlarkctl

import "net/http"

var jobOperations = []operation{
	{use: "job list", method: http.MethodGet, path: crds + "jobs", short: "List Jobs, archived ones too",
		query: optional("tagSelector", "labelSelector", "fieldSelector", "tenant", "limit", "offset", "order"), columns: jobColumns},
	{use: "job summaries", method: http.MethodGet, path: crds + "job-summaries", short: "List administrator job summaries",
		query: optional("tagSelector", "labelSelector", "fieldSelector", "tenant", "limit", "offset", "order"), columns: "NAME=name PHASE=phase"},
	{use: "job tags", method: http.MethodGet, path: crds + "jobs/tags", short: "List the tags Jobs carry", columns: "KEY=key VALUES=values"},
	{use: "job start <name...>", method: http.MethodPost, path: crds + "jobs/{name}/start", short: "Start a Job, an archived one too",
		unasked: "it starts a Job; a running one stays as it is", wait: jobSettled},
	{use: "job stop <name...>", method: http.MethodPatch, path: crds + "jobs/{name}", short: "Stop a Job", body: `{"spec":{"suspended":true}}`,
		note: "Its workers end.", wait: jobStopped},
	{use: "job restart <name...>", method: http.MethodPatch, path: crds + "jobs/{name}", short: "Restart a Job",
		body: `{"metadata":{"annotations":{"rlark.io/restarted-at":"{now}"}},"spec":{"suspended":false}}`, note: "Its workers end and start again.",
		wait: jobRestarted},
	{use: "job display-name <name> <displayName>", method: http.MethodPatch, path: crds + "jobs/{name}", short: "Set a Job's display name",
		body: `{"metadata":{"annotations":{"rlark.io/display-name":"{displayName}"}}}`},
	{use: "job set-tags <name> [key=value[,value]...]", method: http.MethodPatch, path: crds + "jobs/{name}", short: "Replace a Job's tags",
		fill: fillTags, note: "The tags it had go."},
	{use: "job log-values <name>", method: http.MethodGet, path: crds + "jobs/{name}/logs/label-values",
		short: "The workers (or another label's values) a Job's stored logs have",
		query: []parameter{{path: "label", value: "pod"}, {path: "from"}, {path: "to"}, {path: "task"}, {path: "pod"}}, columns: "*"},

	{use: "workflow stop <name...>", method: http.MethodPatch, path: crds + "workflows/{name}", short: "Stop a Workflow",
		body: `{"spec":{"suspended":true}}`, note: "Its Jobs end."},
	{use: "workflow start <name...>", method: http.MethodPatch, path: crds + "workflows/{name}", short: "Start a Workflow",
		body: `{"spec":{"suspended":false}}`, unasked: "it starts a Workflow; a running one stays as it is"},

	{use: "pod list", method: http.MethodGet, path: crds + "pods", short: "List workers",
		query:   optional("namespace", "labelSelector", "fieldSelector", "limit", "continue"),
		columns: "NAME=metadata.name TASK=spec.taskName POD=spec.podName NODE=status.node PHASE=status.phase NAMESPACE=metadata.namespace"},
	{use: "pod get <name>", method: http.MethodGet, path: crds + "pods/{name}", short: "Read a worker", query: required("namespace")},
	{use: "pod patch <name>", method: http.MethodPatch, path: crds + "pods/{name}", short: "Patch a worker (--data)", query: required("namespace"),
		takesBody: true, note: patched},
	{use: "pod events <name>", method: http.MethodGet, path: crds + "pods/{name}/events", short: "A worker's events"},

	{use: "domain create <name>", method: http.MethodPost, path: crds + "domains", short: "Create a network domain",
		body:   `{"apiVersion":"rlinf.io/v1alpha1","kind":"Domain","metadata":{"name":"{name}"}}`,
		fields: []parameter{{path: "spec.cidr", value: "10.244.0.0/16"}}, unasked: "it is new: a name that exists is refused"},
}
