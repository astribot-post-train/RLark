package rlarkctl

import (
	"net/http"

	"github.com/rlinf/rlark/apps/rlark/astribot/robotbatch"
)

const placeTags = "/api/v1/place-tags"

// rollCallRobot is the one robot of a roll call, by its name, namespace and node_uid.
func rollCallRobot(args []string) []robotbatch.Ref {
	return []robotbatch.Ref{{Name: args[0], Namespace: args[1], NodeUID: args[2]}}
}

var robotGroups = []group{
	{name: "robot", short: "Robots: their Nodes' power, holder, claim, cameras", operations: []operation{
		{verb: "list", method: http.MethodGet, path: nodes, short: "List robots with their holder, power and claim",
			query: optional("namespace"),
			answer: answerForm{kind: listAnswer, columns: []column{
				{"NAME", "metadata.name"}, {"DISPLAY", "spec.displayName"}, {"PLACE", "metadata.labels[rlark.io/place]"}, {"PLACE-SET", "metadata.labels[rlark.io/robot-place]"},
				{"MODEL", "metadata.labels[rlark.io/robot-model]"},
				{"HOLDER", "metadata.labels[rlark.io/robot-holder]"}, {"POWER", "metadata.labels[rlark.io/power-state]"},
				{"DESIRED", "metadata.labels[rlark.io/power-desired]"}, {"CALIBRATED", "metadata.labels[rlark.io/calibrated]"}, {"CLAIM", "metadata.labels[rlark.io/robot-claim]"},
				{"NAMESPACE", "metadata.namespace"},
			}, rows: items, only: "metadata.labels[rlark.io/robot-model]"}},
		{verb: "claim", arguments: takes("name"), method: http.MethodPut, path: nodes + "/{name}/robot-claim",
			short: "Claim a robot for a Run, or renew the claim", query: []parameter{nodeNamespace, {path: "renew"}},
			body: bodyForm{fields: []parameter{
				{path: "holder", required: true}, {path: "job"}, {path: "leaseSeconds", kind: numberField, value: "60"},
			}},
			unasked: "a robot that another holds is refused, and programs renew"},
		{verb: "release", arguments: takes("name"), method: http.MethodDelete, path: nodes + "/{name}/robot-claim",
			short: "Release a robot's claim",
			query: []parameter{nodeNamespace, {path: "holder"}, {path: "force"}, {path: "reason"}},
			note:  "The Run that holds it loses the robot."},
		{verb: "restart-driver", arguments: takes("name"), method: http.MethodPost, path: nodes + "/{name}/robot-restart",
			short: "Restart the driver (or motors and driver) for the Run that holds the robot", query: inNodeNamespace,
			body: bodyForm{
				id:     idField{name: "request_id", prefix: "ctl-"},
				fields: []parameter{{path: "level", value: "driver"}, {path: "holder", required: true}},
			},
			note: "The robot's driver stops; the arms come down."},
		{verb: "machine-restart", arguments: takes("name"), method: http.MethodPost, path: nodes + "/{name}/machine-restart",
			short: "Queue a UID-bound restart: an administrator gives --resource-version (the Node's), a station operator --cluster-id",
			query: required("namespace"),
			body: bodyForm{fields: []parameter{
				{path: "node_uid", required: true}, {path: "request_id", required: true}, {path: "resource_version"},
				{path: "cluster_id"},
			}},
			note: "The station records the request before the device evaluates its maintenance checks."},
		{verb: "mark", arguments: takesEach("name"), method: http.MethodPut, path: nodes + "/{name}/station-mark",
			short: "Mark a robot for repair or disable it; --mark= clears", query: inNodeNamespace,
			body:     bodyForm{fields: []parameter{{path: "mark", required: true}, {path: "reason"}, {path: "holder"}}},
			note:     "A mark takes the robot from the Run that holds it, and no Run can claim it until the mark is cleared.",
			together: true},
		{verb: "call", arguments: takesEach("name"), method: http.MethodPut, path: nodes + "/{name}/robot-call",
			short: "Toggle a robot's locate call (red lamp, with voice unless call-mute)", query: inNodeNamespace,
			body: bodyForm{fields: []parameter{{path: "active", kind: boolField, required: true}}}, together: true},
		{verb: "call-mute", arguments: takesEach("name"), method: http.MethodPut, path: nodes + "/{name}/robot-call-mute",
			short: "Mute or unmute the voice of a robot's calls, manual and repair", query: inNodeNamespace,
			body: bodyForm{fields: []parameter{{path: "muted", kind: boolField, required: true}}}, together: true},
		{verb: "pose", arguments: takesEach("name"), method: http.MethodPut, path: nodes + "/{name}/robot-pose",
			short: "Keep a robot at its home pose while idle and ready (--desired=home); --desired= clears", query: inNodeNamespace,
			body: bodyForm{fields: required("desired")},
			note: "With desired home the robot moves by itself as soon as it is idle and ready, which may be now or later: " +
				"its surroundings must stay clear.",
			together: true},
		{verb: "roll-call-status", arguments: takes("name", "namespace", "node_uid"), method: http.MethodPost,
			path: crds + "robots/pose", short: "Read a robot's latest roll call",
			body: bodyForm{own: func(args []string) object {
				return object{"action": "roll_call_status", "robots": rollCallRobot(args)}
			}},
			unasked: "only reads status"},
		{verb: "stop-roll-call", arguments: takes("name", "namespace", "node_uid", "request_id"), method: http.MethodPost,
			path: crds + "robots/pose", short: "End a specific robot roll call",
			body: bodyForm{own: func(args []string) object {
				return object{"action": "roll_call_stop", "request_id": args[3], "robots": rollCallRobot(args)}
			}},
			unasked: "only ends the identified operation"},
		{verb: "station", arguments: takes("name", "station"), method: http.MethodPut, path: nodes + "/{name}/station",
			short: "Set the station number a robot stands at", query: inNodeNamespace,
			body: bodyForm{own: func(args []string) object { return object{"station": args[1]} }}},
		{verb: "place", arguments: takes("name", "place"), method: http.MethodPut, path: nodes + "/{name}/robot-place",
			short: `Set the place, row-number as 2-3, of a robot that cannot read it off its hands ("" clears it)`, query: inNodeNamespace,
			body: bodyForm{own: func(args []string) object { return object{"place": args[1]} }}},
		{verb: "calibrations", arguments: takes("name"), method: http.MethodGet, path: nodes + "/{name}/calibrations",
			short: "The newest rounds of a robot's camera calibration", query: inNodeNamespace,
			answer: listOf([]column{{"ID", "id"}, {"STARTED", "started_at"}, {"FINISHED", "finished_at"}, {"PASSED", "passed"},
				{"PLACE", "place"}, {"HOLDER", "holder"}, {"METHOD", "method"}})},
		{verb: "calibration", arguments: takes("name", "id"), method: http.MethodGet, path: nodes + "/{name}/calibrations/{id}",
			short: "One round of a robot's camera calibration with its poses", query: inNodeNamespace},
		{verb: "calibration-picture", arguments: takes("name", "id", "number", "picture"), method: http.MethodGet,
			path: nodes + "/{name}/calibrations/{id}/poses/{number}/pictures/{picture}", short: "A picture of a calibration's pose to --out",
			query: inNodeNamespace, answer: answerForm{kind: rawAnswer}},
		{verb: "add-calibration-pose", arguments: takes("name", "id", "number"), method: http.MethodPut,
			path: nodes + "/{name}/calibrations/{id}/poses/{number}", short: "Keep one pose of a calibration round (--file)",
			query: inNodeNamespace, body: bodyForm{whole: true}},
		{verb: "finish-calibration", arguments: takes("name", "id"), method: http.MethodPut,
			path: nodes + "/{name}/calibrations/{id}/result", short: "Finish a calibration round (--file) and put its result in force",
			query: inNodeNamespace, body: bodyForm{whole: true},
			note: "Applications that read it correct the robot's cameras by it."},
		{verb: "set-calibration", arguments: takes("name", "id"), method: http.MethodPut, path: nodes + "/{name}/calibration",
			short: `Put a finished calibration round in force again; "" clears it, for a camera that was changed or knocked`, query: inNodeNamespace,
			body: bodyForm{own: func(args []string) object { return object{"id": args[1]} }},
			note: "Applications that read it correct the robot's cameras by it; without one they stand as designed."},
		{verb: "hardware-history", arguments: takes("name"), method: http.MethodGet, path: nodes + "/{name}/hardware-history",
			short: "Hardware trend for one robot (admin)",
			query: []parameter{nodeNamespace, {path: "metric", required: true}, {path: "hours", required: true}}},
		{verb: "hardware", arguments: takes("name"), method: http.MethodGet, path: nodes + "/{name}/hardware-summary",
			short: "Current host utilization for a robot and optional same-cluster peers",
			query: []parameter{nodeNamespace, {path: "peers"}}},
		{verb: "logs", arguments: takes("name"), method: http.MethodGet, path: nodes + "/{name}/station-logs",
			short: "The Station container's latest 200 lines", query: inNodeNamespace, answer: answerForm{kind: rawAnswer}},
		{verb: "ssh-keys", method: http.MethodGet, path: "/api/v1/robot-ssh",
			short:  "Every node's ssh keys: its (a robot's x86's) and a robot's Orin's host keys and their accounts' own",
			answer: listOf([]column{{"NAME", "name"}, {"ADDRESS", "address"}, {"X86", "x86.account"}, {"ORIN", "orin.address"}})},
		{verb: "ssh-config", method: http.MethodGet, path: "/api/v1/robot-ssh",
			short: "An ssh_config with every node: Host <node> it (a robot's x86), <node>-orin a robot's Orin through the x86",
			query: []parameter{{path: "format", value: "ssh_config"}}, answer: answerForm{kind: rawAnswer}},
		{verb: "known-hosts", method: http.MethodGet, path: "/api/v1/robot-ssh",
			short: "The known_hosts lines of every node and robot's Orin, by the names robot ssh-config gives them",
			query: []parameter{{path: "format", value: "known_hosts"}}, answer: answerForm{kind: rawAnswer}},
		{verb: "place-tags", method: http.MethodGet, path: placeTags,
			short: "The AprilTags (36h11) of every place (row-number), left and right gripper: a robot that has one stands there",
			query: optional("rows"), answer: listOf([]column{{"PLACE", "name"}, {"LEFT", "left.id"}, {"RIGHT", "right.id"}})},
		{verb: "place-tags-pdf", method: http.MethodGet, path: placeTags, short: "The place tags to print, a line per row of the hall, to --out",
			query: []parameter{{path: "rows"}, {path: "format", value: "pdf"}}, answer: answerForm{kind: rawAnswer}},
		{verb: "desk-pdf", method: http.MethodGet, path: placeTags, short: "The one-page desk sheet, the same everywhere, to --out",
			query: []parameter{{path: "format", value: "desk"}}, answer: answerForm{kind: rawAnswer}},
		{verb: "cameras", arguments: takes("name"), method: http.MethodGet, path: nodes + "/{name}/cameras",
			short: "A robot's cameras and their state", query: inNodeNamespace},
		{verb: "camera", arguments: takes("name", "view"), method: http.MethodGet, path: nodes + "/{name}/cameras/{view}.jpg",
			short: "A camera's newest frame (head, torso, wrist_left, wrist_right, wall) to --out",
			query: []parameter{nodeNamespace, {path: "cluster_id"}, {path: "node_uid"}}, answer: answerForm{kind: rawAnswer}},
		{verb: "camera-stream", arguments: takes("name", "view"), method: http.MethodGet,
			path: nodes + "/{name}/cameras/{view}/stream", short: "A camera's MJPEG stream to --out until interrupted",
			query:  []parameter{nodeNamespace, {path: "cluster_id"}, {path: "node_uid"}, {path: "fps", value: "5"}},
			answer: answerForm{kind: rawAnswer}},
	}, composites: []composite{
		(*options).robotPower, (*options).robotStopMove, (*options).robotTakeover, (*options).robotReturn, (*options).robotReboot,
	}},
}
