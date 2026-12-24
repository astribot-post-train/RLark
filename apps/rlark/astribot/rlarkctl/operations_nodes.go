package rlarkctl

import "net/http"

const dataPlaneNodes = "/api/v1/data-plane-nodes"

var managementNode = wholeObject("management Node", nodes+"/{name}", inNodeNamespace, patched)

var nodeGroups = []group{
	{name: "node", short: "Nodes", operations: append(managementNode, []operation{
		{verb: "list", method: http.MethodGet, path: nodes, short: "List Nodes",
			query: optional("namespace", "limit", "continue"),
			answer: listOf([]column{
				{"NAME", "metadata.name"}, {"DISPLAY", "spec.displayName"}, {"NAMESPACE", "metadata.namespace"},
				{"PHASE", "status.phase"}, {"UNSCHEDULABLE", "spec.unschedulable"},
			})},
		{verb: "create", method: http.MethodPost, path: nodes, short: "Create a management Node (--file)",
			query: required("namespace"), body: bodyForm{whole: true}, note: patched},
		{verb: "cordon", arguments: takesEach("name"), method: http.MethodPatch, path: nodes + "/{name}",
			short: "Stop new work on a Node", query: inNodeNamespace,
			body: bodyForm{own: always(object{"spec": object{"unschedulable": true}})}},
		{verb: "uncordon", arguments: takesEach("name"), method: http.MethodPost, path: nodes + "/{name}/uncordon",
			short: "Let work on a Node again; a drain ends too", query: inNodeNamespace},
		{verb: "drain", arguments: takesEach("name"), method: http.MethodPost, path: nodes + "/{name}/drain",
			short: "Stop a Node's work", query: inNodeNamespace,
			note: "The Jobs on it stop and stay stopped until they are started."},
		{verb: "undrain", arguments: takesEach("name"), method: http.MethodPost, path: nodes + "/{name}/undrain",
			short: "End a Node's drain", query: inNodeNamespace},
		{verb: "recover", arguments: takesEach("name"), method: http.MethodPost, path: nodes + "/{name}/recover",
			short: "End a Node's drain and cordon", query: inNodeNamespace},
		{verb: "forget", arguments: takesEach("name"), method: http.MethodDelete, path: nodes + "/{name}",
			short: "Delete the management Node only (the console's unmanage); the machine stays in its cluster",
			query: inNodeNamespace, note: "RLark no longer manages the node. To take the machine out, use node remove."},
		{verb: "annotate", arguments: takes("name"), method: http.MethodPatch, path: nodes + "/{name}",
			short: "Set or take away a Node's management annotations (city, models, category)", query: inNodeNamespace,
			body: bodyForm{filling: annotationsFilling}, note: patched},
		{verb: "label", arguments: takes("name"), method: http.MethodPatch, path: nodes + "/{name}/patch-labels",
			short: "Set or take away labels of the member cluster's Node", query: inNodeNamespace,
			body: bodyForm{filling: labelsFilling}, note: patched},
		{verb: "taint", arguments: takes("name"), method: http.MethodPatch, path: nodes + "/{name}/patch-labels",
			short: "Replace the taints of the member cluster's Node (- takes them all away)", query: inNodeNamespace,
			body: bodyForm{filling: taintsFilling}, note: patched},
		{verb: "display-name", arguments: takes("name", "displayName"), method: http.MethodPut,
			path: nodes + "/{name}/display-name", short: `Set a Node's display name ("" clears it)`, query: inNodeNamespace,
			body: bodyForm{own: func(args []string) object { return object{"displayName": args[1]} }}},
		{verb: "network", arguments: takes("name"), method: http.MethodGet, path: "/api/v1/node-networks/{name}",
			short: "A Node's tunnel address and links", query: []parameter{nodeCluster}},
		{verb: "site-list", method: http.MethodGet, path: "/api/v1/site-nodes",
			short: "A cluster's Nodes as the site network sees them: identity, links, clock",
			query: []parameter{{path: "cluster_id", required: true}, {path: "label"}}, answer: listOf(nil)},
		{verb: "site-get", arguments: takes("name"), method: http.MethodGet, path: "/api/v1/site-nodes/{name}",
			short: "A Node as the site network sees it", query: []parameter{nodeCluster}},
		{verb: "watch", method: http.MethodGet, path: "/api/v1/station/node-events",
			short: "Every Node, then each change, a JSON object a line", answer: answerForm{kind: rawAnswer}},
		{verb: "operations", method: http.MethodGet, path: nodeOperations,
			short: "A cluster's joins and removals",
			query: []parameter{{path: "cluster_id", required: true}, {path: "limit"}, {path: "continue"}},
			answer: listOf([]column{
				{"NAME", "metadata.name"}, {"ACTION", "spec.action"}, {"NODE", "spec.nodeName"},
				{"PHASE", "status.phase"}, {"STAGE", "status.stage"}, {"CREATED", "metadata.creationTimestamp"},
			})},
		{verb: "operation", arguments: takes("name"), method: http.MethodGet, path: nodeOperations + "/{name}",
			short: "Read a join or a removal", query: required("cluster_id")},
		{verb: "unmanaged", method: http.MethodGet, path: dataPlaneNodes, short: "The clusters' own Nodes, managed or not",
			answer: listAt("clusters", []column{
				{"CLUSTER", "cluster"}, {"NAMESPACE", "namespace"}, {"ERROR", "error"}, {"NODES", "nodes"},
			})},
		{verb: "unmanaged-in", arguments: takes("agent_id"), method: http.MethodGet, path: dataPlaneNodes + "/{agent_id}",
			short: "One cluster's own Nodes, managed or not",
			answer: listAt("nodes", []column{
				{"NAME", "name"}, {"READY", "ready"}, {"MANAGED", "managed"},
			})},
		{verb: "manage", arguments: takes("agent_id", "node"), method: http.MethodPost,
			path: dataPlaneNodes + "/{agent_id}/nodes/{node}/manage", short: "Manage a Node of a cluster"},
		{verb: "unmanage", arguments: takes("agent_id", "node"), method: http.MethodPost,
			path: dataPlaneNodes + "/{agent_id}/nodes/{node}/unmanage", short: "Stop managing a Node of a cluster",
			note: "RLark no longer schedules on it."},
	}...), composites: []composite{(*options).nodeRemove}},
}
