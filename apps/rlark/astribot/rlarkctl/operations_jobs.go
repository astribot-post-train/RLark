package rlarkctl

import (
	"net/http"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	jobs "github.com/rlinf/rlark/apps/rlark/pkg/controllermanager/job"
)

var (
	jobRuns      = ending{"status.phase", []string{"Running", "Succeeded"}, []string{"Failed", "Stopped"}}
	jobSettled   = &waitFor{path: namedJob, ending: jobRuns, current: ofGeneration}
	jobCreated   = &waitFor{path: answeredIn(crds + "jobs"), ending: jobRuns, current: ofGeneration}
	jobRestarted = &waitFor{path: namedJob, ending: jobRuns, current: ofRestart}
	jobStopped   = &waitFor{path: namedJob, current: ofGeneration,
		ending: ending{field: "status.phase", done: []string{"Stopped", "Succeeded", "Failed"}}}
)

func namedJob(s started) string { return jobPath(s.args[0]) }

func suspended(yes bool) object { return object{"spec": object{"suspended": yes}} }

// restartedNow starts a stopped Job too.
func restartedNow([]string) object {
	now := time.Now().UTC().Format(time.RFC3339)
	return merge(suspended(false), object{"metadata": object{"annotations": object{jobs.RestartedAtAnnotation: now}}})
}

var (
	jobResource = resource{name: "job", note: "The Job and its record go.",
		createNote: "An archived job of the same name is replaced.", createWait: jobCreated}
	taskResource = resource{name: "task", query: required("namespace"), note: "Its workers end.", columns: []column{
		{"NAME", "metadata.name"}, {"NAMESPACE", "metadata.namespace"}, {"JOB", "metadata.labels[rlinf.io/job]"},
		{"PHASE", "status.phase"}, {"NODE", "status.observedNode"},
	}}
	workflowResource = resource{name: "workflow", note: "The Workflow and its Jobs go.",
		createNote: "An archived workflow of the same name is replaced.", columns: []column{
			{"NAME", "metadata.name"}, {"PHASE", "status.phase"}, {"SUSPENDED", "spec.suspended"},
			{"CREATED", "metadata.creationTimestamp"},
		}}
	domainResource = resource{name: "domain", note: "Jobs can no longer use it.", noCreate: true, columns: []column{
		{"NAME", "metadata.name"}, {"CIDR", "spec.cidr"}, {"PHASE", "status.phase"}, {"CREATED", "metadata.creationTimestamp"},
	}}
)

var jobGroups = []group{
	{name: "job", short: "Jobs", operations: append(jobResource.operations(), []operation{
		{verb: "list", method: http.MethodGet, path: crds + "jobs", short: "List Jobs, archived ones too",
			query: optional("tagSelector", "labelSelector", "fieldSelector", "tenant", "limit", "offset", "order"),
			answer: listOf([]column{
				{"NAME", "metadata.name"}, {"DISPLAY", "metadata.annotations[" + stations.DisplayNameAnnotation + "]"}, {"PHASE", "status.phase"},
				{"SUSPENDED", "spec.suspended"}, {"BY", "metadata.annotations[rlark.io/submitted-by]"},
				{"CREATED", "metadata.creationTimestamp"},
			})},
		{verb: "summaries", method: http.MethodGet, path: crds + "job-summaries", short: "List administrator job summaries",
			query:  optional("tagSelector", "labelSelector", "fieldSelector", "tenant", "limit", "offset", "order"),
			answer: listOf([]column{{"NAME", "name"}, {"PHASE", "phase"}})},
		{verb: "tags", method: http.MethodGet, path: crds + "jobs/tags", short: "List the tags Jobs carry",
			answer: listOf([]column{{"KEY", "key"}, {"VALUES", "values"}})},
		{verb: "start", arguments: takesEach("name"), method: http.MethodPost, path: crds + "jobs/{name}/start",
			short: "Start a Job, an archived one too", unasked: "it starts a Job; a running one stays as it is", wait: jobSettled},
		{verb: "stop", arguments: takesEach("name"), method: http.MethodPatch, path: crds + "jobs/{name}", short: "Stop a Job",
			body: bodyForm{own: always(suspended(true))}, note: "Its workers end.", wait: jobStopped},
		{verb: "restart", arguments: takesEach("name"), method: http.MethodPatch, path: crds + "jobs/{name}", short: "Restart a Job",
			body: bodyForm{own: restartedNow},
			note: "Its workers end and start again.", wait: jobRestarted},
		{verb: "display-name", arguments: takes("name", "displayName"), method: http.MethodPatch, path: crds + "jobs/{name}",
			short: "Set a Job's display name",
			body: bodyForm{own: func(args []string) object {
				return object{"metadata": object{"annotations": object{stations.DisplayNameAnnotation: args[1]}}}
			}}},
		{verb: "set-tags", arguments: takes("name"), method: http.MethodPatch, path: crds + "jobs/{name}",
			short: "Replace a Job's tags", body: bodyForm{filling: tagsFilling}, note: "The tags it had go."},
		{verb: "log-values", arguments: takes("name"), method: http.MethodGet, path: crds + "jobs/{name}/logs/label-values",
			short:  "The workers (or another label's values) a Job's stored logs have",
			query:  []parameter{{path: "label", value: "pod"}, {path: "from"}, {path: "to"}, {path: "task"}, {path: "pod"}},
			answer: listAt("values", nil)},
	}...), composites: []composite{(*options).jobWait, (*options).jobCleanStart, (*options).jobLogs}},
	{name: "task", short: "Tasks of Jobs", operations: taskResource.operations()},
	{name: "workflow", short: "Workflows", operations: append(workflowResource.operations(), []operation{
		{verb: "stop", arguments: takesEach("name"), method: http.MethodPatch, path: crds + "workflows/{name}",
			short: "Stop a Workflow", body: bodyForm{own: always(suspended(true))}, note: "Its Jobs end."},
		{verb: "start", arguments: takesEach("name"), method: http.MethodPatch, path: crds + "workflows/{name}",
			short: "Start a Workflow", body: bodyForm{own: always(suspended(false))},
			unasked: "it starts a Workflow; a running one stays as it is"},
	}...)},
	{name: "pod", short: "Workers (Pods) of Jobs", operations: []operation{
		{verb: "list", method: http.MethodGet, path: crds + "pods", short: "List workers",
			query: optional("namespace", "labelSelector", "fieldSelector", "limit", "continue"),
			answer: listOf([]column{
				{"NAME", "metadata.name"}, {"TASK", "spec.taskName"}, {"POD", "spec.podName"}, {"NODE", "status.node"},
				{"PHASE", "status.phase"}, {"NAMESPACE", "metadata.namespace"},
			})},
		{verb: "get", arguments: takes("name"), method: http.MethodGet, path: crds + "pods/{name}", short: "Read a worker",
			query: required("namespace")},
		{verb: "patch", arguments: takes("name"), method: http.MethodPatch, path: crds + "pods/{name}",
			short: "Patch a worker (--data)", query: required("namespace"), body: bodyForm{whole: true}, note: patched},
		{verb: "events", arguments: takes("name"), method: http.MethodGet, path: crds + "pods/{name}/events",
			short: "A worker's events"},
	}, composites: []composite{(*options).podTerminal, (*options).podUpload, (*options).podDownload}},
	{name: "domain", short: "Network domains", operations: append(domainResource.operations(), []operation{
		{verb: "create", arguments: takes("name"), method: http.MethodPost, path: crds + "domains",
			short: "Create a network domain",
			body: bodyForm{
				own: func(args []string) object {
					return object{"apiVersion": "rlinf.io/v1alpha1", "kind": "Domain", "metadata": object{"name": args[0]}}
				},
				fields: []parameter{{path: "spec.cidr", value: "10.244.0.0/16"}},
			},
			unasked: "it is new: a name that exists is refused"},
	}...)},
}
