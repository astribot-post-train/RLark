package rlarkctl

import "net/http"

var (
	provisioned = &waitFor{path: answeredIn("/api/v1/cluster-provisions"), field: "data.status.phase",
		done: succeeded, failed: []string{"Failed"}}
	reprovisioned = &waitFor{path: provisioned.path, field: provisioned.field,
		done: succeeded, failed: provisioned.failed, fresh: writtenSince}
	joined = &waitFor{path: answeredIn("/api/v1/station/node-joins"), field: "data.status.phase",
		done: succeeded, failed: []string{"Failed"}}
	rejoined = &waitFor{path: joined.path, field: joined.field,
		done: succeeded, failed: joined.failed, fresh: writtenSince}
	nodeOperated = &waitFor{path: func(s started) string {
		cluster, _ := s.given["cluster_id"].(string)
		return nodeOperationAddress(s.answered.Name, cluster)
	}, field: "status.phase", done: succeeded, failed: []string{"Failed", "Blocked"}}
)

var machineGroups = []group{
	{name: "station", short: "Site node records", operations: []operation{
		{verb: "list", method: http.MethodGet, path: "/api/v1/station/stations", short: "List site node records",
			query: optional("cluster_id", "q", "phase", "model", "zone", "power_state", "occupancy", "alert_only", "sort", "limit", "continue"),
			answer: listOf([]column{
				{"NAME", "metadata.name"}, {"NAMESPACE", "metadata.namespace"}, {"STATE", "status.node.state"},
				{"RETIRED", "spec.retired"}, {"SEEN", "status.node.lastSeenTime"},
			})},
		{verb: "get", arguments: takes("name"), method: http.MethodGet, path: "/api/v1/station/stations/{name}",
			short: "Read a site node record", query: []parameter{nodeCluster}},
		{verb: "summary", method: http.MethodGet, path: "/api/v1/station/summary", short: "Counts of the sites' nodes",
			query: optional("cluster_id")},
		{verb: "delete", arguments: takesEach("name"), method: http.MethodDelete, path: "/api/v1/station/stations/{name}",
			short: "Delete the record of a removed or never-reporting node", query: required("cluster_id"),
			note: "The record and its history go."},
		{verb: "forget-conflict", arguments: takes("name"), method: http.MethodDelete,
			path: "/api/v1/station/stations/{name}/conflict", short: "Clear the stale enrollment of a Node UID conflict",
			query: required("cluster_id", "record_uid"), note: "The enrollment with that record UID goes."},
		{verb: "body-state", arguments: takes("name"), method: http.MethodGet, path: "/api/v1/station/stations/{name}/body-state",
			short: "A robot's latest body state", query: []parameter{nodeCluster, nodeUID}},
		{verb: "operation", arguments: takes("name", "id"), method: http.MethodGet,
			path: "/api/v1/station/stations/{name}/operations/{id}", short: "Read device feedback for an operation you submitted",
			query: required("cluster_id", "node_uid")},
		{verb: "images", arguments: takes("name"), method: http.MethodGet, path: "/api/v1/station/stations/{name}/running-images",
			short: "The images that run on a node", query: []parameter{nodeCluster, nodeUID},
			answer: listOf([]column{{"NAMESPACE", "namespace"}, {"POD", "pod"}, {"CONTAINER", "container"}, {"IMAGE", "image"}})},
	}},
	{name: "provision", short: "Making a new cluster from its first machine", operations: []operation{
		{verb: "list", method: http.MethodGet, path: "/api/v1/cluster-provisions",
			short: "List the clusters made from a machine",
			answer: listOf([]column{
				{"NAME", "metadata.name"}, {"TYPE", "spec.type"}, {"SITE", "spec.site"}, {"PHASE", "status.phase"},
				{"STAGE", "status.stage"}, {"CREATED", "metadata.creationTimestamp"},
			})},
		{verb: "get", arguments: takes("name"), method: http.MethodGet, path: "/api/v1/cluster-provisions/{name}",
			short: "One cluster's making, stage by stage"},
		{verb: "create", method: http.MethodPost, path: "/api/v1/cluster-provisions",
			short: "Make a cluster from a machine RLark logs in to",
			body: bodyForm{
				fields: []parameter{
					{path: "type", required: true}, {path: "site", required: true}, {path: "cluster"},
					{path: "address", required: true}, {path: "port", kind: numberField, value: "22"},
					{path: "user", required: true}, {path: "tunnel_endpoint"},
				},
				secrets: required("password"),
			},
			note: "RLark installs a control plane on the machine.", wait: provisioned},
		{verb: "create-by-code", method: http.MethodPost, path: "/api/v1/cluster-provisions",
			short: "Make a cluster whose first machine joins by a code (provision code)",
			body: bodyForm{
				fields: []parameter{
					{path: "type", required: true}, {path: "site", required: true}, {path: "cluster"},
					{path: "node_name", required: true},
				},
			},
			unasked: "it is new: a name or a site that exists is refused"},
		{verb: "code", arguments: takes("name"), method: http.MethodPost, path: "/api/v1/cluster-provisions/{name}/code",
			short:  "A join code for the first machine; an earlier one stops working",
			body:   bodyForm{fields: []parameter{{path: "ttl_seconds", kind: numberField, value: "3600"}}},
			answer: answerForm{kind: sealedAnswer}, note: "An earlier code stops working."},
		{verb: "retry", arguments: takes("name"), method: http.MethodPost, path: "/api/v1/cluster-provisions/{name}/retry",
			short: "Go on from the stage a making stopped at",
			body:  bodyForm{fields: required("user"), secrets: required("password")},
			note:  "RLark logs in to the machine and goes on changing it.", wait: reprovisioned},
		{verb: "clear", arguments: takes("name"), method: http.MethodPost, path: "/api/v1/cluster-provisions/{name}/clear",
			short: "Take away a making that stopped, with what it left",
			body: bodyForm{
				fields:  []parameter{{path: "user"}, {path: "machine_gone", kind: boolField}},
				secrets: optional("password"),
			},
			note: "What the making put on the machine is removed."},
	}},
	{name: "machine", short: "Machines found on the sites' networks, and their joining", operations: []operation{
		{verb: "list", method: http.MethodGet, path: "/api/v1/station/machines",
			short: "List the machines RLark knows of, nodes or not", query: optional("site", "phase"),
			answer: listOf([]column{
				{"NAME", "name"}, {"SITE", "site"}, {"CLASS", "node_class"}, {"TYPE", "machine_type"}, {"PHASE", "phase"},
				{"ADDRESS", "address"}, {"CLUSTER", "cluster_id"}, {"NODE", "node_name"}, {"HOLDER", "holder"},
				{"PROBLEM", "problem"}, {"SEEN", "last_seen"},
			})},
		{verb: "admit", method: http.MethodPost, path: "/api/v1/station/machines/admit",
			short: "Join found machines as nodes of a cluster",
			body: bodyForm{
				fields: []parameter{
					{path: "cluster_id", required: true}, {path: "machine_type", value: "Robot"}, {path: "node_class"},
					{path: "machine_model"}, {path: "labels", kind: mapField}, {path: "holder"},
				},
				filling: machinesFilling,
			},
			note: "RLark logs in to the machines and makes them nodes."},
		{verb: "rejoin", arguments: takes("machine"), method: http.MethodPost, path: "/api/v1/station/machines/{machine}/rejoin",
			short: "Join a robot again that joined before, by one retry",
			body: bodyForm{
				id:     idField{name: "request_id", prefix: "rejoin-"},
				fields: []parameter{{path: "cluster_id", required: true}, {path: "robot_model"}, {path: "request_id"}},
			},
			note: "RLark logs in to the robot and joins it again.",
			wait: nodeOperated},
		{verb: "withdraw", arguments: takesEach("machine"), method: http.MethodPost,
			path: "/api/v1/station/machines/{machine}/withdraw", short: "Take back a join or change of hands that stopped",
			note: "A node stays one, held as before; another machine waits to be admitted again."},
		{verb: "forget", arguments: takesEach("machine"), method: http.MethodDelete, path: "/api/v1/station/machines/{machine}",
			short: "Forget a machine that is not a node, e.g. one gone for good",
			note:  "Seen again, it is found anew and must be admitted again."},
	}},
	{name: "admission", short: "Join codes", operations: []operation{
		{verb: "list", method: http.MethodGet, path: "/api/v1/station/node-admissions",
			short: "List a cluster's join codes; never the codes",
			query: []parameter{{path: "cluster_id", required: true}, {path: "limit"}, {path: "continue"}},
			answer: listOf([]column{
				{"NODE", "node_name"}, {"STATE", "state"}, {"REASON", "reason"}, {"EXPIRES", "expires_at"}, {"BY", "issued_by"},
				{"STUCK", "stuck"},
			})},
		{verb: "issue", method: http.MethodPost, path: "/api/v1/station/node-admissions", short: "Give out a join code",
			body: bodyForm{
				fields: []parameter{
					{path: "cluster_id", required: true}, {path: "node_name", required: true}, {path: "site"}, {path: "address"},
					{path: "uplink"}, {path: "node_class"}, {path: "machine.category"}, {path: "machine.model"},
					{path: "labels", kind: mapField}, {path: "taints", kind: listField}, {path: "ttl_seconds", kind: numberField},
					{path: "public", kind: boolField},
				},
			},
			answer: answerForm{kind: sealedAnswer},
			note:   "If the node has an admission, this takes its place and the earlier code stops working."},
		{verb: "reissue", arguments: takes("node"), method: http.MethodPost,
			path: "/api/v1/station/node-admissions/{node}/reissue", short: "Give out a new code; the earlier one stops working",
			query:  required("cluster_id"),
			body:   bodyForm{own: always(object{}), fields: []parameter{{path: "ttl_seconds", kind: numberField}}},
			answer: answerForm{kind: sealedAnswer}, note: "The earlier code stops working."},
		{verb: "revoke", arguments: takesEach("node"), method: http.MethodPost, path: "/api/v1/station/node-admissions/{node}/revoke",
			short: "Withdraw a code before it is used", query: required("cluster_id")},
		{verb: "clear", arguments: takes("node"), method: http.MethodPost, path: nodeOperations,
			short: "Clear a join that did not finish, to start over",
			body: bodyForm{
				own:    func(args []string) object { return object{"action": "Remove", "node_name": args[0]} },
				id:     idField{name: "request_id", prefix: "restart-"},
				fields: required("cluster_id"),
			},
			note: "What RLark keeps of the node is removed.",
			wait: nodeOperated},
	}},
	{name: "join", short: "Joins over SSH", operations: []operation{
		{verb: "list", method: http.MethodGet, path: "/api/v1/station/node-joins", short: "List a cluster's joins over SSH",
			query: required("cluster_id"),
			answer: listOf([]column{
				{"NAME", "metadata.name"}, {"NODE", "spec.nodeName"}, {"PHASE", "status.phase"}, {"STAGE", "status.stage"},
				{"CREATED", "metadata.creationTimestamp"},
			})},
		{verb: "get", arguments: takes("name"), method: http.MethodGet, path: "/api/v1/station/node-joins/{name}",
			short: "Read a join (<cluster>.<node>)"},
		{verb: "create", method: http.MethodPost, path: "/api/v1/station/node-joins", short: "Join a server by logging in to it",
			body: bodyForm{
				fields: []parameter{
					{path: "cluster_id", required: true}, {path: "address", required: true}, {path: "port", kind: numberField},
					{path: "user", required: true}, {path: "node_name"}, {path: "tunnel_endpoint"}, {path: "machine_name"},
					{path: "machine_type"}, {path: "machine_model"}, {path: "host_key"}, {path: "host_key_algorithm"},
					{path: "labels", kind: mapField},
				},
				secrets: []parameter{{path: "password", required: true}, {path: "sudo_password"}},
			},
			note: "RLark logs in to the machine and makes it a node.", wait: joined},
		{verb: "retry", arguments: takes("name"), method: http.MethodPost, path: "/api/v1/station/node-joins/{name}/retry",
			short: "Go on from the stage a join stopped at",
			body: bodyForm{
				fields:  required("user"),
				secrets: []parameter{{path: "password", required: true}, {path: "sudo_password"}},
			},
			note: "RLark logs in to the machine and goes on changing it.", wait: rejoined},
		{verb: "clear", arguments: takes("name"), method: http.MethodPost, path: "/api/v1/station/node-joins/{name}/clear",
			short: "Take away a join that is not running, with what it left",
			body: bodyForm{
				fields:  []parameter{{path: "user"}, {path: "machine_gone", kind: boolField}},
				secrets: optional("password", "sudo_password"),
			},
			note: "What the join put on the machine is removed."},
	}},
	{name: "nodeclass", short: "Machine classes: passwords and naming", operations: []operation{
		{verb: "access", arguments: takes("name"), method: http.MethodGet, path: "/api/v1/station/node-classes/{name}/access",
			short: "Which passwords of a class have been entered; never the passwords"},
		{verb: "set-access", arguments: takes("name"), method: http.MethodPut, path: "/api/v1/station/node-classes/{name}/access",
			short: "Enter a class's passwords",
			body:  bodyForm{secrets: []parameter{{path: "node_password", required: true}, {path: "sudo_password"}}},
			note:  "They take the place of the stored ones."},
		{verb: "naming", arguments: takes("name"), method: http.MethodPut, path: "/api/v1/station/node-classes/{name}/naming",
			short: "Set how a class's machines are named",
			body: bodyForm{
				fields: []parameter{
					{path: "nodeName", required: true}, {path: "displayName"}, {path: "labels", kind: mapField},
					{path: "bodySerial"},
				},
			},
			note: "What is not given goes from the naming. Nodes that have a name keep it."},
	}},
	{name: "robotmodel", short: "Robot models", operations: []operation{
		{verb: "list", method: http.MethodGet, path: "/api/v1/station/robot-models", short: "List robot models",
			answer: listOf([]column{{"NAME", "name"}, {"DISPLAY", "displayName"}, {"VENDOR", "vendor"}, {"REFERENCES", "references"}})},
		{verb: "delete", arguments: takesEach("name"), method: http.MethodDelete, path: "/api/v1/station/robot-models/{name}",
			short: "Delete a model nothing refers to", together: true},
	}},
}
