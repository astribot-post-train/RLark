package rlarkctl

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// operation is one request of the console's API as a command. The table below is all of them; commands.go makes the
// cobra commands from it, and what takes more than one request is in composites (jobs.go, robots.go, …).
type operation struct {
	// use is "<group> <verb> <arg>…": <arg> fills {arg} of the path and the body, <arg...> (last) repeats the request
	// for each one, [arg...] are arguments that fill makes the body from.
	use, method, path string
	short             string
	// query are the query's parameters as flags: name, name! (required), name=default. The defaults @namespace,
	// @cluster and @uid are those of the Node the first argument names.
	query string
	// body is the request's body, with {arg}, {now} and {id} (a new id) in its texts.
	body string
	// fields are the body's fields as flags, by path, with :number, :bool, :list or :map, then ! (required) or =default.
	// An operation with fields takes a whole body with --data or --file too.
	fields string
	// takesBody: the body is what --data or --file gives.
	takesBody bool
	// secrets are the body's fields that are typed at the terminal without echo, or read from --<field>-file; those
	// with ? only from a file.
	secrets string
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
	// private are the body's fields, besides the secrets, whose values the question does not show.
	private string
	// allOf is the body's list of clusters that the server takes for all of them when it is empty: --all names them all.
	allOf string
	// columns make the answer a list ("NAME=path …", or * for its plain fields). --select of the group's other commands
	// names by the first column, and the first two are shown when they ask; only is a select that always holds.
	columns, only string
	// wait is how --wait follows what the request started.
	wait *waitFor
	// together: the targets are asked for all at once (a site's robots are set together), not one after another.
	together bool
}

// waitFor reads a path ({arg}, {flag} and {.field} of the answer filled in) until field has one of done, or of failed.
type waitFor struct {
	path, field  string
	done, failed []string
	// fresh says that the object read is of what the request started: what was there before does not end the wait.
	fresh func(ctx context.Context, c *client, answer, object any) (bool, error)
}

const (
	crds  = "/api/v1/rlinf.io/v1alpha1/"
	nodes = crds + "nodes"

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
	rejoined      = &waitFor{path: joined.path, field: joined.field, done: nodeOpDone, failed: joined.failed, fresh: writtenSince}
	joined        = &waitFor{path: "/api/v1/station/node-joins/{.data.metadata.name}", field: "data.status.phase", done: nodeOpDone, failed: []string{"Failed"}}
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

func operations() []operation {
	get, post, put, patch, remove := "GET", "POST", "PUT", "PATCH", "DELETE"
	ops := []operation{
		{use: "job list", method: get, path: crds + "jobs", short: "List Jobs, archived ones too", query: "tagSelector labelSelector fieldSelector tenant limit offset order", columns: jobColumns},
		{use: "job summaries", method: get, path: crds + "job-summaries", short: "List administrator job summaries", query: "tagSelector labelSelector fieldSelector tenant limit offset order", columns: "NAME=name PHASE=phase"},
		{use: "job tags", method: get, path: crds + "jobs/tags", short: "List the tags Jobs carry", columns: "KEY=key VALUES=values"},
		{use: "job start <name...>", method: post, path: crds + "jobs/{name}/start", short: "Start a Job, an archived one too", unasked: "it starts a Job; a running one stays as it is", wait: jobSettled},
		{use: "job stop <name...>", method: patch, path: crds + "jobs/{name}", short: "Stop a Job", body: `{"spec":{"suspended":true}}`, note: "Its workers end.", wait: jobStopped},
		{use: "job restart <name...>", method: patch, path: crds + "jobs/{name}", short: "Restart a Job", body: `{"metadata":{"annotations":{"rlark.io/restarted-at":"{now}"}},"spec":{"suspended":false}}`, note: "Its workers end and start again.", wait: jobRestarted},
		{use: "job display-name <name> <displayName>", method: patch, path: crds + "jobs/{name}", short: "Set a Job's display name", body: `{"metadata":{"annotations":{"rlark.io/display-name":"{displayName}"}}}`},
		{use: "job set-tags <name> [key=value[,value]...]", method: patch, path: crds + "jobs/{name}", short: "Replace a Job's tags", fill: fillTags, note: "The tags it had go."},
		{use: "job log-values <name>", method: get, path: crds + "jobs/{name}/logs/label-values", short: "The workers (or another label's values) a Job's stored logs have", query: "label=pod from to task pod", columns: "*"},

		{use: "workflow stop <name...>", method: patch, path: crds + "workflows/{name}", short: "Stop a Workflow", body: `{"spec":{"suspended":true}}`, note: "Its Jobs end."},
		{use: "workflow start <name...>", method: patch, path: crds + "workflows/{name}", short: "Start a Workflow", body: `{"spec":{"suspended":false}}`, unasked: "it starts a Workflow; a running one stays as it is"},

		{use: "pod list", method: get, path: crds + "pods", short: "List workers", query: "namespace labelSelector fieldSelector limit continue", columns: "NAME=metadata.name TASK=spec.taskName POD=spec.podName NODE=status.node PHASE=status.phase NAMESPACE=metadata.namespace"},
		{use: "pod get <name>", method: get, path: crds + "pods/{name}", short: "Read a worker", query: "namespace!"},
		{use: "pod patch <name>", method: patch, path: crds + "pods/{name}", short: "Patch a worker (--data)", query: "namespace!", takesBody: true, note: patched},
		{use: "pod events <name>", method: get, path: crds + "pods/{name}/events", short: "A worker's events"},

		{use: "node list", method: get, path: nodes, short: "List Nodes", query: "namespace limit continue", columns: nodeColumns},
		{use: "node get <name>", method: get, path: nodes + "/{name}", short: "Read a Node", query: "namespace=@namespace"},
		{use: "node create", method: post, path: nodes, short: "Create a management Node (--file)", query: "namespace!", takesBody: true, note: patched},
		{use: "node replace <name>", method: put, path: nodes + "/{name}", short: "Replace a management Node (--file)", query: "namespace=@namespace", takesBody: true, note: patched},
		{use: "node patch <name...>", method: patch, path: nodes + "/{name}", short: "Patch a management Node (--data)", query: "namespace=@namespace", takesBody: true, note: patched},
		{use: "node cordon <name...>", method: patch, path: nodes + "/{name}", short: "Stop new work on a Node", query: "namespace=@namespace", body: `{"spec":{"unschedulable":true}}`},
		{use: "node uncordon <name...>", method: post, path: nodes + "/{name}/uncordon", short: "Let work on a Node again; a drain ends too", query: "namespace=@namespace"},
		{use: "node drain <name...>", method: post, path: nodes + "/{name}/drain", short: "Stop a Node's work", query: "namespace=@namespace", note: "The Jobs on it stop and stay stopped until they are started."},
		{use: "node undrain <name...>", method: post, path: nodes + "/{name}/undrain", short: "End a Node's drain", query: "namespace=@namespace"},
		{use: "node recover <name...>", method: post, path: nodes + "/{name}/recover", short: "End a Node's drain and cordon", query: "namespace=@namespace"},
		{use: "node forget <name...>", method: remove, path: nodes + "/{name}", short: "Delete the management Node only (the console's unmanage); the machine stays in its cluster", query: "namespace=@namespace", note: "RLark no longer manages the node. To take the machine out, use node remove."},
		{use: "node annotate <name> [key=value|key-...]", method: patch, path: nodes + "/{name}", short: "Set or take away a Node's management annotations (city, models, category)", query: "namespace=@namespace", fill: fillAnnotations, note: patched},
		{use: "node label <name> [key=value|key-...]", method: patch, path: nodes + "/{name}/patch-labels", short: "Set or take away labels of the member cluster's Node", query: "namespace=@namespace", fill: fillLabels, note: patched},
		{use: "node taint <name> [key=value:effect...|-]", method: patch, path: nodes + "/{name}/patch-labels", short: "Replace the taints of the member cluster's Node (- takes them all away)", query: "namespace=@namespace", fill: fillTaints, note: patched},
		{use: "node display-name <name> <displayName>", method: put, path: nodes + "/{name}/display-name", short: `Set a Node's display name ("" clears it)`, query: "namespace=@namespace", body: `{"displayName":"{displayName}"}`},
		{use: "node network <name>", method: get, path: "/api/v1/node-networks/{name}", short: "A Node's tunnel address and links", query: "cluster_id=@cluster"},
		{use: "node site-list", method: get, path: "/api/v1/site-nodes", short: "A cluster's Nodes as the site network sees them: identity, links, clock", query: "cluster_id! label", columns: "*"},
		{use: "node site-get <name>", method: get, path: "/api/v1/site-nodes/{name}", short: "A Node as the site network sees it", query: "cluster_id=@cluster"},
		{use: "node watch", method: get, path: "/api/v1/station/node-events", short: "Every Node, then each change, a JSON object a line", raw: true},
		{use: "node operations", method: get, path: "/api/v1/station/node-operations", short: "A cluster's joins and removals", query: "cluster_id! limit continue", columns: opColumns},
		{use: "node operation <name>", method: get, path: "/api/v1/station/node-operations/{name}", short: "Read a join or a removal", query: "cluster_id!"},
		{use: "node unmanaged", method: get, path: "/api/v1/data-plane-nodes", short: "The clusters' own Nodes, managed or not", columns: "CLUSTER=cluster NAMESPACE=namespace ERROR=error NODES=nodes"},
		{use: "node unmanaged-in <agent_id>", method: get, path: "/api/v1/data-plane-nodes/{agent_id}", short: "One cluster's own Nodes, managed or not", columns: "NAME=name READY=ready MANAGED=managed"},
		{use: "node manage <agent_id> <node>", method: post, path: "/api/v1/data-plane-nodes/{agent_id}/nodes/{node}/manage", short: "Manage a Node of a cluster"},
		{use: "node unmanage <agent_id> <node>", method: post, path: "/api/v1/data-plane-nodes/{agent_id}/nodes/{node}/unmanage", short: "Stop managing a Node of a cluster", note: "RLark no longer schedules on it."},

		{use: "robot list", method: get, path: nodes, short: "List robots with their holder, power and claim", query: "namespace", columns: robotColumns, only: "metadata.labels[rlark.io/robot-model]!="},
		{use: "robot claim <name>", method: put, path: nodes + "/{name}/robot-claim", short: "Claim a robot for a Run, or renew the claim", query: "namespace=@namespace renew", fields: "holder! job leaseSeconds:number=60", unasked: "a robot that another holds is refused, and programs renew"},
		{use: "robot release <name>", method: remove, path: nodes + "/{name}/robot-claim", short: "Release a robot's claim", query: "namespace=@namespace holder force reason", note: "The Run that holds it loses the robot."},
		{use: "robot restart-driver <name>", method: post, path: nodes + "/{name}/robot-restart", short: "Restart the driver (or motors and driver) for the Run that holds the robot", query: "namespace=@namespace", body: `{"request_id":"ctl-{id}"}`, fields: "level=driver holder!", note: "The robot's driver stops; the arms come down."},
		{use: "robot machine-restart <name>", method: post, path: nodes + "/{name}/machine-restart", short: "Queue a UID-bound restart: an administrator gives --resource-version (the Node's), a station operator --cluster-id", query: "namespace!", fields: "node_uid! request_id! resource_version cluster_id", note: "The station records the request before the device evaluates its maintenance checks."},
		{use: "robot mark <name...>", method: put, path: nodes + "/{name}/station-mark", short: "Mark a robot for repair or disable it; --mark= clears", query: "namespace=@namespace", fields: "mark! reason holder", note: "A mark takes the robot from the Run that holds it, and no Run can claim it until the mark is cleared.", together: true},
		{use: "robot call <name...>", method: put, path: nodes + "/{name}/robot-call", short: "Toggle a robot's locate call (red lamp, with voice unless call-mute)", query: "namespace=@namespace", fields: "active:bool!", together: true},
		{use: "robot call-mute <name...>", method: put, path: nodes + "/{name}/robot-call-mute", short: "Mute or unmute the voice of a robot's calls, manual and repair", query: "namespace=@namespace", fields: "muted:bool!", together: true},
		{use: "robot pose <name...>", method: put, path: nodes + "/{name}/robot-pose", short: "Keep a robot at its home pose while idle and ready (--desired=home); --desired= clears", query: "namespace=@namespace", fields: "desired!", note: "With desired home the robot moves by itself as soon as it is idle and ready, which may be now or later: its surroundings must stay clear.", together: true},
		{use: "robot roll-call-status <name> <namespace> <node_uid>", method: post, path: crds + "robots/pose", short: "Read a robot's latest roll call", body: `{"action":"roll_call_status","request_id":"","robots":[{"name":"{name}","namespace":"{namespace}","node_uid":"{node_uid}"}]}`, unasked: "only reads status"},
		{use: "robot stop-roll-call <name> <namespace> <node_uid> <request_id>", method: post, path: crds + "robots/pose", short: "End a specific robot roll call", body: `{"action":"roll_call_stop","request_id":"{request_id}","robots":[{"name":"{name}","namespace":"{namespace}","node_uid":"{node_uid}"}]}`, unasked: "only ends the identified operation"},
		{use: "robot station <name> <station>", method: put, path: nodes + "/{name}/station", short: "Set the station number a robot stands at", query: "namespace=@namespace", body: `{"station":"{station}"}`},
		{use: "robot hardware-history <name>", method: get, path: nodes + "/{name}/hardware-history", short: "Hardware trend for one robot (admin)", query: "namespace=@namespace metric! hours!"},
		{use: "robot hardware <name>", method: get, path: nodes + "/{name}/hardware-summary", short: "Current host utilization for a robot and optional same-cluster peers", query: "namespace=@namespace peers"},
		{use: "robot logs <name>", method: get, path: nodes + "/{name}/station-logs", short: "The Station container's latest 200 lines", query: "namespace=@namespace", raw: true},
		{use: "robot ssh-keys", method: get, path: "/api/v1/robot-ssh", short: "Every node's ssh keys: its (a robot's x86's) and a robot's Orin's host keys and their accounts' own", columns: "NAME=name ADDRESS=address X86=x86.account ORIN=orin.address"},
		{use: "robot ssh-config", method: get, path: "/api/v1/robot-ssh", short: "An ssh_config with every node: Host <node> it (a robot's x86), <node>-orin a robot's Orin through the x86", query: "format=ssh_config", raw: true},
		{use: "robot known-hosts", method: get, path: "/api/v1/robot-ssh", short: "The known_hosts lines of every node and robot's Orin, by the names robot ssh-config gives them", query: "format=known_hosts", raw: true},
		{use: "robot cameras <name>", method: get, path: nodes + "/{name}/cameras", short: "A robot's cameras and their state", query: "namespace=@namespace"},
		{use: "robot camera <name> <view>", method: get, path: nodes + "/{name}/cameras/{view}.jpg", short: "A camera's newest frame (head, torso, wrist_left, wrist_right, wall) to --out", query: "namespace=@namespace cluster_id node_uid", raw: true},
		{use: "robot camera-stream <name> <view>", method: get, path: nodes + "/{name}/cameras/{view}/stream", short: "A camera's MJPEG stream to --out until interrupted", query: "namespace=@namespace cluster_id node_uid fps=5", raw: true},

		{use: "station list", method: get, path: "/api/v1/station/stations", short: "List site node records", query: "cluster_id q phase model zone power_state occupancy alert_only sort limit continue", columns: "NAME=metadata.name NAMESPACE=metadata.namespace STATE=status.node.state RETIRED=spec.retired SEEN=status.node.lastSeenTime"},
		{use: "station get <name>", method: get, path: "/api/v1/station/stations/{name}", short: "Read a site node record", query: "cluster_id=@cluster"},
		{use: "station summary", method: get, path: "/api/v1/station/summary", short: "Counts of the sites' nodes", query: "cluster_id"},
		{use: "station delete <name...>", method: remove, path: "/api/v1/station/stations/{name}", short: "Delete the record of a removed or never-reporting node", query: "cluster_id!", note: "The record and its history go."},
		{use: "station forget-conflict <name>", method: remove, path: "/api/v1/station/stations/{name}/conflict", short: "Clear the stale enrollment of a Node UID conflict", query: "cluster_id! record_uid!", note: "The enrollment with that record UID goes."},
		{use: "station body-state <name>", method: get, path: "/api/v1/station/stations/{name}/body-state", short: "A robot's latest body state", query: "cluster_id=@cluster node_uid=@uid"},
		{use: "station operation <name> <id>", method: get, path: "/api/v1/station/stations/{name}/operations/{id}", short: "Read device feedback for an operation you submitted", query: "cluster_id! node_uid!"},
		{use: "station images <name>", method: get, path: "/api/v1/station/stations/{name}/running-images", short: "The images that run on a node", query: "cluster_id=@cluster node_uid=@uid", columns: "NAMESPACE=namespace POD=pod CONTAINER=container IMAGE=image"},

		{use: "cluster list", method: get, path: "/api/v1/clusters", short: "List clusters", columns: clusterColumns},
		{use: "cluster get <id>", method: get, path: "/api/v1/clusters/{id}", short: "Read a cluster"},
		{use: "cluster cordon <id...>", method: post, path: "/api/v1/clusters/{id}/cordon", short: "Stop new work in a cluster"},
		{use: "cluster uncordon <id...>", method: post, path: "/api/v1/clusters/{id}/uncordon", short: "Let work in a cluster again"},
		{use: "cluster drain <id...>", method: post, path: "/api/v1/clusters/{id}/drain", short: "Stop a cluster's work", note: "Every Job in it stops."},
		{use: "cluster location <id>", method: put, path: "/api/v1/clusters/{id}/location", short: "Set where a cluster is (its nodes show it); empty takes it away", fields: "location!"},
		{use: "cluster undrain <id...>", method: post, path: "/api/v1/clusters/{id}/undrain", short: "End a cluster's drain"},
		{use: "cluster delist <id...>", method: post, path: "/api/v1/clusters/{id}/delist", short: "Take a cluster off the list", note: "Users no longer see it."},
		{use: "cluster restore <id...>", method: post, path: "/api/v1/clusters/{id}/restore", short: "Put a delisted cluster back"},
		{use: "cluster delete <id>", method: post, path: "/api/v1/clusters/{id}/delete", short: "Delete a cluster", note: "RLark forgets the cluster and everything it keeps of it."},
		{use: "cluster type <id> <clusterType>", method: put, path: "/api/v1/clusters/{id}/cluster-type", short: "Set a cluster's type, gpu or robot", body: `{"clusterType":"{clusterType}"}`},
		{use: "cluster display-name <id> <displayName>", method: put, path: "/api/v1/clusters/{id}/display-name", short: `Set a cluster's display name ("" clears it)`, body: `{"displayName":"{displayName}"}`},
		{use: "cluster node-agents <id>", method: put, path: "/api/v1/clusters/{id}/node-agents", short: "Declare a cluster's node agents (--data)", fields: "enabled:bool! image nodeSelector:map", note: "The declaration becomes what is given: not enabled removes every node agent of the cluster, another image replaces them all, and a nodeSelector or a rollout that is not given goes (then they are on every managed node)."},

		{use: "provision list", method: get, path: "/api/v1/cluster-provisions", short: "List the clusters made from a machine", columns: "NAME=metadata.name TYPE=spec.type SITE=spec.site PHASE=status.phase STAGE=status.stage CREATED=metadata.creationTimestamp"},
		{use: "provision get <name>", method: get, path: "/api/v1/cluster-provisions/{name}", short: "One cluster's making, stage by stage"},
		{use: "provision create", method: post, path: "/api/v1/cluster-provisions", short: "Make a cluster from a machine RLark logs in to", fields: "type! site! cluster address! port:number=22 user! tunnel_endpoint", secrets: "password", note: "RLark installs a control plane on the machine.", wait: provisioned},
		{use: "provision create-by-code", method: post, path: "/api/v1/cluster-provisions", short: "Make a cluster whose first machine joins by a code (provision code)", fields: "type! site! cluster node_name!", unasked: "it is new: a name or a site that exists is refused"},
		{use: "provision code <name>", method: post, path: "/api/v1/cluster-provisions/{name}/code", short: "A join code for the first machine; an earlier one stops working", fields: "ttl_seconds:number=3600", sealed: true, note: "An earlier code stops working."},
		{use: "provision retry <name>", method: post, path: "/api/v1/cluster-provisions/{name}/retry", short: "Go on from the stage a making stopped at", fields: "user!", secrets: "password", note: "RLark logs in to the machine and goes on changing it.", wait: reprovisioned},
		{use: "provision clear <name>", method: post, path: "/api/v1/cluster-provisions/{name}/clear", short: "Take away a making that stopped, with what it left", fields: "user machine_gone:bool", secrets: "password?", note: "What the making put on the machine is removed."},

		{use: "machine list", method: get, path: "/api/v1/station/machines", short: "List the machines RLark knows of, nodes or not", query: "site phase", columns: "NAME=name SITE=site CLASS=node_class TYPE=machine_type PHASE=phase ADDRESS=address CLUSTER=cluster_id NODE=node_name HOLDER=holder PROBLEM=problem SEEN=last_seen"},
		{use: "machine admit [machine[=number]...]", method: post, path: "/api/v1/station/machines/admit", short: "Join found machines as nodes of a cluster", fields: "cluster_id! machine_type=Robot node_class machine_model labels:map holder", fill: fillMachines, note: "RLark logs in to the machines and makes them nodes."},
		{use: "machine rejoin <machine>", method: post, path: "/api/v1/station/machines/{machine}/rejoin", short: "Join a robot again that joined before, by one retry", body: `{"request_id":"rejoin-{id}"}`, fields: "cluster_id! robot_model request_id", note: "RLark logs in to the robot and joins it again.",
			wait: &waitFor{path: "/api/v1/station/node-operations/{.data.metadata.name}?cluster_id={cluster_id}", field: "status.phase", done: nodeOpDone, failed: nodeOpBad}},
		{use: "machine withdraw <machine...>", method: post, path: "/api/v1/station/machines/{machine}/withdraw", short: "Take back a join or change of hands that stopped", note: "A node stays one, held as before; another machine waits to be admitted again."},
		{use: "machine forget <machine...>", method: remove, path: "/api/v1/station/machines/{machine}", short: "Forget a machine that is not a node, e.g. one gone for good", note: "Seen again, it is found anew and must be admitted again."},

		{use: "admission list", method: get, path: "/api/v1/station/node-admissions", short: "List a cluster's join codes; never the codes", query: "cluster_id! limit continue", columns: "NODE=node_name STATE=state REASON=reason EXPIRES=expires_at BY=issued_by STUCK=stuck"},
		{use: "admission issue", method: post, path: "/api/v1/station/node-admissions", short: "Give out a join code", fields: "cluster_id! node_name! site address uplink node_class machine.category machine.model labels:map taints:list ttl_seconds:number public:bool", sealed: true, note: "If the node has an admission, this takes its place and the earlier code stops working."},
		{use: "admission reissue <node>", method: post, path: "/api/v1/station/node-admissions/{node}/reissue", short: "Give out a new code; the earlier one stops working", query: "cluster_id!", body: "{}", fields: "ttl_seconds:number", sealed: true, note: "The earlier code stops working."},
		{use: "admission revoke <node...>", method: post, path: "/api/v1/station/node-admissions/{node}/revoke", short: "Withdraw a code before it is used", query: "cluster_id!"},
		{use: "admission clear <node>", method: post, path: "/api/v1/station/node-operations", short: "Clear a join that did not finish, to start over", body: `{"request_id":"restart-{id}","action":"Remove","node_name":"{node}"}`, fields: "cluster_id!", note: "What RLark keeps of the node is removed.", wait: &waitFor{path: "/api/v1/station/node-operations/{.metadata.name}?cluster_id={cluster_id}", field: "status.phase", done: nodeOpDone, failed: nodeOpBad}},

		{use: "join list", method: get, path: "/api/v1/station/node-joins", short: "List a cluster's joins over SSH", query: "cluster_id!", columns: "NAME=metadata.name NODE=spec.nodeName PHASE=status.phase STAGE=status.stage CREATED=metadata.creationTimestamp"},
		{use: "join get <name>", method: get, path: "/api/v1/station/node-joins/{name}", short: "Read a join (<cluster>.<node>)"},
		{use: "join create", method: post, path: "/api/v1/station/node-joins", short: "Join a server by logging in to it", fields: "cluster_id! address! port:number user! node_name tunnel_endpoint machine_name machine_type machine_model host_key host_key_algorithm labels:map", secrets: "password sudo_password?", note: "RLark logs in to the machine and makes it a node.", wait: joined},
		{use: "join retry <name>", method: post, path: "/api/v1/station/node-joins/{name}/retry", short: "Go on from the stage a join stopped at", fields: "user!", secrets: "password sudo_password?", note: "RLark logs in to the machine and goes on changing it.", wait: rejoined},
		{use: "join clear <name>", method: post, path: "/api/v1/station/node-joins/{name}/clear", short: "Take away a join that is not running, with what it left", fields: "user machine_gone:bool", secrets: "password? sudo_password?", note: "What the join put on the machine is removed."},

		{use: "nodeclass access <name>", method: get, path: "/api/v1/station/node-classes/{name}/access", short: "Which passwords of a class have been entered; never the passwords"},
		{use: "nodeclass set-access <name>", method: put, path: "/api/v1/station/node-classes/{name}/access", short: "Enter a class's passwords", secrets: "node_password sudo_password?", note: "They take the place of the stored ones."},
		{use: "nodeclass naming <name>", method: put, path: "/api/v1/station/node-classes/{name}/naming", short: "Set how a class's machines are named", fields: "nodeName! displayName labels:map bodySerial", note: "What is not given goes from the naming. Nodes that have a name keep it."},
		{use: "robotmodel list", method: get, path: "/api/v1/station/robot-models", short: "List robot models", columns: "NAME=name DISPLAY=displayName VENDOR=vendor REFERENCES=references"},
		{use: "robotmodel delete <name...>", method: remove, path: "/api/v1/station/robot-models/{name}", short: "Delete a model nothing refers to", together: true},

		{use: "network get", method: get, path: "/api/v1/station/site-network", short: "The site network: sites, members, what cannot be reached"},
		{use: "network spec", method: get, path: "/api/v1/station/site-network/spec", short: "What is declared of the site network"},
		{use: "network set-spec", method: put, path: "/api/v1/station/site-network/spec", short: "Replace declared nodes, names or sites (--file, of network spec -o json)", takesBody: true, note: "Each list in the file replaces the declared one whole."},
		{use: "network scan <site>", method: post, path: "/api/v1/station/site-network/sites/{site}/scan", short: "Scan a site for machines now", body: `{"id":"{id}"}`, fields: "id", unasked: "it only looks",
			wait: &waitFor{path: "/api/v1/station/site-network/sites/{site}/scan", field: "phase", done: nodeOpDone, failed: []string{"Failed", "TimedOut"}}},
		{use: "network scan-status <site>", method: get, path: "/api/v1/station/site-network/sites/{site}/scan", short: "A site's latest scan"},
		{use: "network overview", method: get, path: "/api/v1/network/overview", short: "The nodes' network as observability measured it (the Gateway's --network-observability)", query: "cluster node"},
		{use: "network paths", method: get, path: "/api/v1/network/paths", short: "The measured paths between nodes", query: "snapshotId cluster node cursor limit transport state source destination sort order", columns: "*"},
		{use: "network path-samples <id>", method: get, path: "/api/v1/network/paths/{id}/samples", short: "A path's samples over time", query: "snapshotId rangeSeconds", columns: "*"},

		{use: "addon catalog", method: get, path: "/api/v1/addons", short: "The add-ons there are", columns: "NAME=name VERSION=version DESCRIPTION=description"},
		{use: "addon show <name>", method: get, path: "/api/v1/addons/{name}", short: "One add-on of the catalog, with its parameters"},
		{use: "addon list", method: get, path: "/api/v1/installed-addons", short: "The installed add-ons", query: "cluster", columns: "NAME=metadata.name CLUSTER=clusterId VERSION=spec.version PHASE=status.phase MESSAGE=status.message"},
		{use: "addon list-in <cluster>", method: get, path: "/api/v1/clusters/{cluster}/addons", short: "A cluster's add-ons", columns: "NAME=metadata.name VERSION=spec.version PHASE=status.phase MESSAGE=status.message"},
		{use: "addon get <cluster> <name>", method: get, path: "/api/v1/clusters/{cluster}/addons/{name}", short: "Read an installed add-on"},
		{use: "addon install <cluster>", method: post, path: "/api/v1/clusters/{cluster}/addons", short: "Install an add-on", fields: "addonName! version! values:map", note: "It runs on the cluster's nodes from then on."},
		{use: "addon remove <cluster> <name...>", method: remove, path: "/api/v1/clusters/{cluster}/addons/{name}", short: "Uninstall an add-on", note: "What it runs on the cluster's nodes goes."},

		{use: "upgrade list", method: get, path: "/api/v1/upgrade-jobs", short: "List upgrades", columns: "NAME=metadata.name PHASE=status.phase TOTAL=status.totalClusters DONE=status.upgradedClusters FAILED=status.failedClusters IMAGE=spec.image"},
		{use: "upgrade get <name>", method: get, path: "/api/v1/upgrade-jobs/{name}", short: "Read an upgrade"},
		{use: "upgrade create", method: post, path: "/api/v1/upgrade-jobs", short: "Upgrade the agents of clusters", fields: "spec.image! spec.clusterNames:list spec.configPatch spec.strategy.concurrency:number=1 spec.strategy.failureTolerate:number=0 spec.strategy.timeoutSeconds:number=600 spec.strategy.autoRollback:bool=true", allOf: "spec.clusterNames", note: "The agents of these clusters are replaced by the image's.",
			wait: &waitFor{path: "/api/v1/upgrade-jobs/{.metadata.name}", field: "status.phase", done: nodeOpDone, failed: []string{"Failed"}}},
		{use: "upgrade delete <name...>", method: remove, path: "/api/v1/upgrade-jobs/{name}", short: "Delete an upgrade's record"},

		{use: "registry list", method: get, path: "/api/v1/image-registries", short: "List registries", columns: "ID=id NAME=name REGISTRY=registry USERNAME=username CLUSTERS=clusterSelection"},
		{use: "registry get <id>", method: get, path: "/api/v1/image-registries/{id}", short: "Read a registry"},
		{use: "registry create", method: post, path: "/api/v1/image-registries", short: "Add a registry", fields: "name! registry! username clusterSelection.mode=None clusterSelection.clusters:list", secrets: "password", note: "The clusters selected get its pull credential."},
		{use: "registry update <id>", method: put, path: "/api/v1/image-registries/{id}", short: "Change a registry; its password stays without --password-file", fields: "name! registry! username clusterSelection.mode! clusterSelection.clusters:list", secrets: "password?", note: "Clusters that are not selected lose its pull credential."},
		{use: "registry delete <id...>", method: remove, path: "/api/v1/image-registries/{id}", short: "Delete a registry", note: "The clusters lose its pull credential."},
		{use: "registry password <id>", method: get, path: "/api/v1/image-registries/{id}/password", short: "Read a registry's password to --out; the read is audited", sealed: true},
		{use: "registry repositories <id>", method: get, path: "/api/v1/image-registries/{id}/repositories", short: "List a registry's repositories", query: "last", columns: "*"},
		{use: "registry tags <id>", method: get, path: "/api/v1/image-registries/{id}/tags", short: "List a repository's tags", query: "repository! last", columns: "*"},
		{use: "registry tag-details <id>", method: get, path: "/api/v1/image-registries/{id}/tag-details", short: "List a repository's tags with digest, time, size and platforms", query: "repository! last", columns: "TAG=tag DIGEST=digest CREATED=created SIZE=size PLATFORMS=platforms ERROR=error"},
		{use: "registry manifest <id>", method: get, path: "/api/v1/image-registries/{id}/manifest", short: "The digest a tag is", query: "repository! tag!"},
		{use: "image list", method: get, path: "/api/v1/images", short: "List the images Jobs use", columns: "*"},

		{use: "storage list", method: get, path: "/api/v1/storage/storageclass", short: "List storage classes", query: "clusters", columns: "NAME=name TYPE=type PROVIDER=provider BUCKET=bucket PREFIX=prefix CLUSTERS=clusters DESCRIPTION=description"},
		{use: "storage providers", method: get, path: "/api/v1/storage/storageclass/provider", short: "The providers there are", columns: "NAME=name VALUE=value"},
		{use: "storage create", method: post, path: "/api/v1/storage/storageclass", short: "Create a storage class (--file)", fields: "name! type! description clusters:list", secrets: "access_key_secret? password?", unasked: "it is new: a name that exists is refused"},
		{use: "storage update <name>", method: put, path: "/api/v1/storage/storageclass/{name}", short: "Replace a storage class (--file); empty secrets keep what is stored", fields: "type! description clusters:list", secrets: "access_key_secret? password?", note: "The stored class becomes what is given: it leaves clusters that are not named, and another name in the body renames it, under which Jobs then have to mount it."},
		{use: "storage delete <name...>", method: remove, path: "/api/v1/storage/storageclass/{name}", short: "Delete a storage class", note: "Jobs can no longer mount it; its files stay."},
		{use: "storage ls <class>", method: get, path: "/api/v1/storage/storageclass/{class}/list", short: "List a storage's files under --prefix", query: "prefix delimiter marker maxKeys", columns: "KEY=key SIZE=size MODIFIED=last_modified"},
		{use: "storage url <class> <key>", method: get, path: "/api/v1/storage/storageclass/{class}/object/{key...}", short: "A signed address of a file, to --out", query: "expire=3600", sealed: true},
		{use: "storage rm <class> <key...>", method: remove, path: "/api/v1/storage/storageclass/{class}/object/{key...}", short: "Delete a file", note: "The file is deleted; it cannot be brought back."},

		{use: "domain create <name>", method: post, path: crds + "domains", short: "Create a network domain", body: `{"apiVersion":"rlinf.io/v1alpha1","kind":"Domain","metadata":{"name":"{name}"}}`, fields: "spec.cidr=10.244.0.0/16", unasked: "it is new: a name that exists is refused"},

		{use: "certificate list", method: get, path: "/api/v1/certificates/agent", short: "List agent certificates", columns: "*"},
		{use: "certificate get <cluster>", method: get, path: "/api/v1/certificates/agent/{cluster}", short: "Read an agent's certificate and key to --out", sealed: true},
		{use: "certificate sign <cluster>", method: post, path: "/api/v1/certificates/agent", short: "Sign an agent's certificate and key to --out", body: `{"cluster_id":"{cluster}"}`, sealed: true, note: "It takes the place of the cluster's stored certificate."},
		{use: "certificate revoke", method: post, path: "/api/v1/certificates/revoke", short: "Revoke a certificate", fields: "cert_type! serial_number! subject_key_id! reason", note: "Whoever uses the certificate is cut off."},

		{use: "sshkey list", method: get, path: "/api/v1/ssh-user-keys", short: "List SSH public keys", query: "user", columns: "USER=user INDEX=index KEY=public_key ADDED=added_at NOTES=notes"},
		{use: "sshkey add <user>", method: post, path: "/api/v1/ssh-user-keys", short: "Add a public key", body: `{"user":"{user}"}`, fields: "public_key! notes", unasked: "it is new: the user's other keys stay"},

		{use: "secret list", method: get, path: "/api/v1/secrets", short: "List Job secrets; never their values", columns: "NAME=name DESCRIPTION=description CLUSTERS=clusters KEYS=keys BY=createdBy CREATED=createdAt"},
		{use: "secret create", method: post, path: "/api/v1/secrets", short: "Create a Job secret (--file: name, description, clusters, data)", takesBody: true, unasked: "it is new: a name that exists is refused"},
		{use: "secret update <name>", method: put, path: "/api/v1/secrets/{name}", short: "Replace a Job secret's clusters, and its values if given (--file: clusters, data)", takesBody: true, note: "The clusters named are all the clusters it stays in.", private: "data"},
		{use: "secret delete <name...>", method: remove, path: "/api/v1/secrets/{name}", short: "Delete a Job secret", note: "It goes from the management plane and its clusters."},

		{use: "serviceaccount list", method: get, path: "/api/v1/service-accounts", short: "List service accounts; never their tokens", columns: "NAME=name DESCRIPTION=description ROLE=role TENANTS=tenantIds CLUSTERS=deliverClusters BY=createdBy CREATED=createdAt"},
		{use: "serviceaccount create", method: post, path: "/api/v1/service-accounts", short: "Create a service account; its token is given once, to --out", fields: "name! description role=user tenant_ids:list deliver:map", sealed: true, note: "Refused when a Job secret has the name it is to be delivered under."},
		{use: "serviceaccount rotate <name>", method: post, path: "/api/v1/service-accounts/{name}/token", short: "Replace a service account's token, to --out", sealed: true, note: "The earlier token stops working at once."},
		{use: "serviceaccount delete <name...>", method: remove, path: "/api/v1/service-accounts/{name}", short: "Delete a service account", note: "Its token stops working and its delivered secret goes."},

		{use: "user me", method: get, path: "/api/iam/me", short: "Who the session is"},
		{use: "user list", method: get, path: "/api/iam/users", short: "List console users", columns: "ID=id USERNAME=username DISPLAY=displayName ROLE=role DISABLED=disabled LASTLOGIN=lastLoginAt"},
		{use: "user create", method: post, path: "/api/iam/users", short: "Create a console user", fields: "username! displayName! role! disabled:bool", secrets: "password", unasked: "it is new: a name that exists is refused"},
		{use: "user update <id...>", method: put, path: "/api/iam/users/{id}", short: "Change a user's display name and role", fields: "displayName! role! disabled:bool", note: "Its role is what it may do from then on; a disabled user's sessions end."},
		{use: "user delete <id...>", method: remove, path: "/api/iam/users/{id}", short: "Delete a user"},
		{use: "user reset-password <id...>", method: post, path: "/api/iam/users/{id}/reset-password", short: "Set a user's password", secrets: "newPassword", note: "The user's sessions end."},
		{use: "user password", method: post, path: "/api/iam/password", short: "Change one's own password; sign in again after it", secrets: "currentPassword newPassword"},
		{use: "user sessions", method: get, path: "/api/iam/sessions", short: "One's own sessions", columns: "ID=id CREATED=createdAt SEEN=lastSeenAt EXPIRES=expiresAt IP=ip CURRENT=current REVOKED=revokedAt"},
		{use: "user revoke-others", method: post, path: "/api/iam/sessions/revoke-others", short: "End one's other sessions", note: "Every other session of yours ends."},
		{use: "user audit", method: get, path: "/api/iam/audit", short: "The audit log", query: "actor action result limit", columns: "TIME=time ACTOR=actor ACTION=action TARGET=target RESULT=result IP=ip"},

		{use: "tenant list", method: get, path: "/api/v1/tenants", short: "List tenants", columns: "*"},
		{use: "tenant get <id>", method: get, path: "/api/v1/tenants/{id}", short: "Read a tenant"},
		{use: "tenant me", method: get, path: "/api/v1/users/me", short: "Who the Gateway takes the caller for"},
		{use: "tenant users", method: get, path: "/api/v1/users", short: "The Gateway's users"},
		{use: "tenant user <id>", method: get, path: "/api/v1/users/{id}", short: "Read a Gateway user"},

		{use: "systemconfig get", method: get, path: "/api/v1/system-config", short: "Read the system settings"},
		{use: "systemconfig set", method: put, path: "/api/v1/system-config", short: "Save settings: the SSH jump host by flags, the log store by --file", fields: "ssh.jumpHost ssh.jumpPort", note: "Each section given (ssh, log) replaces the stored one whole.", private: "log"},
		{use: "systemconfig api-reference", method: get, path: "/api/v1/api-reference", short: "The API as the console's reference page shows it"},
	}
	// What every one of these resources has.
	for _, resource := range []struct {
		group, query, columns, note, createNote string
		noCreate                                bool
		createWait                              *waitFor
	}{
		{group: "job", note: "The Job and its record go.", createNote: "An archived job of the same name is replaced.",
			createWait: &waitFor{path: crds + "jobs/{.metadata.name}", field: "status.phase", done: jobSettled.done, failed: jobSettled.failed, fresh: ofGeneration}},
		{group: "task", query: "namespace!", columns: "NAME=metadata.name NAMESPACE=metadata.namespace JOB=metadata.labels[rlinf.io/job] PHASE=status.phase NODE=status.observedNode", note: "Its workers end."},
		{group: "workflow", columns: "NAME=metadata.name PHASE=status.phase SUSPENDED=spec.suspended CREATED=metadata.creationTimestamp", note: "The Workflow and its Jobs go.", createNote: "An archived workflow of the same name is replaced."},
		{group: "domain", columns: "NAME=metadata.name CIDR=spec.cidr PHASE=status.phase CREATED=metadata.creationTimestamp", note: "Jobs can no longer use it.", noCreate: true},
	} {
		path, query := crds+resource.group+"s", resource.query
		one := path + "/{name}"
		if resource.columns != "" {
			ops = append(ops, operation{use: resource.group + " list", method: get, path: path, short: "List " + resource.group + "s", query: "namespace labelSelector fieldSelector limit", columns: resource.columns})
		}
		ops = append(ops, operation{use: resource.group + " get <name>", method: get, path: one, short: "Read a " + resource.group, query: query},
			operation{use: resource.group + " replace <name>", method: put, path: one, short: "Replace a " + resource.group + " (--file, of get -o json)", query: query, takesBody: true, note: "The stored " + resource.group + " becomes the file's."},
			operation{use: resource.group + " patch <name...>", method: patch, path: one, short: "Patch a " + resource.group + " (--data, a merge patch)", query: query, takesBody: true, note: patched},
			operation{use: resource.group + " delete <name...>", method: remove, path: one, short: "Delete a " + resource.group, query: query, note: resource.note})
		if !resource.noCreate {
			ops = append(ops, operation{use: resource.group + " create", method: post, path: path, short: "Create a " + resource.group + " (--file)", query: query, takesBody: true, note: resource.createNote, wait: resource.createWait})
		}
	}
	return ops
}

// pairs reads key=value and key- (null: take it away).
func pairs(args []string) (map[string]any, error) {
	if len(args) == 0 {
		return nil, fmt.Errorf("give key=value, or key- to take a key away")
	}
	set := map[string]any{}
	for _, arg := range args {
		if key, value, ok := strings.Cut(arg, "="); ok {
			set[key] = value
		} else if key, ok := strings.CutSuffix(arg, "-"); ok {
			set[key] = nil
		} else {
			return nil, fmt.Errorf("%q is not key=value or key-", arg)
		}
	}
	return set, nil
}

func fillLabels(args []string) (map[string]any, error) {
	set, err := pairs(args)
	return map[string]any{"labels": set}, err
}

// fillTaints: the named taints are all the Node has afterwards, "-" none.
func fillTaints(args []string) (map[string]any, error) {
	taints := []any{}
	for _, arg := range args {
		if arg == "-" {
			continue
		}
		pair, effect, ok := strings.Cut(arg, ":")
		key, value, _ := strings.Cut(pair, "=")
		if !ok || key == "" {
			return nil, fmt.Errorf("%q is not key[=value]:effect", arg)
		}
		taints = append(taints, map[string]any{"key": key, "value": value, "effect": effect})
	}
	if len(args) == 0 {
		return nil, fmt.Errorf("give key[=value]:effect, or - to take every taint away")
	}
	return map[string]any{"taints": taints}, nil
}

func fillAnnotations(args []string) (map[string]any, error) {
	set, err := pairs(args)
	return map[string]any{"metadata": map[string]any{"annotations": set}}, err
}

func fillTags(args []string) (map[string]any, error) {
	tags := []any{}
	for _, arg := range args {
		key, values, ok := strings.Cut(arg, "=")
		if !ok {
			return nil, fmt.Errorf("%q is not key=value[,value]", arg)
		}
		tags = append(tags, map[string]any{"key": key, "values": strings.Split(values, ",")})
	}
	return map[string]any{"spec": map[string]any{"tags": tags}}, nil
}

func fillMachines(args []string) (map[string]any, error) {
	machines := []any{}
	for _, arg := range args {
		name, number, numbered := strings.Cut(arg, "=")
		machine := map[string]any{"name": name}
		if numbered {
			n, err := strconv.Atoi(number)
			if err != nil {
				return nil, fmt.Errorf("%q: the number after = is not a number", arg)
			}
			machine["number"] = n
		}
		machines = append(machines, machine)
	}
	if len(machines) == 0 {
		return nil, fmt.Errorf("name the machines to join")
	}
	return map[string]any{"machines": machines}, nil
}
