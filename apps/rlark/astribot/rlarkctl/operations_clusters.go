package rlarkctl

import (
	"net/http"
	"net/url"
)

const (
	upgradeJobs       = "/api/v1/upgrade-jobs"
	agentCertificates = "/api/v1/certificates/agent"
)

var clusterGroups = []group{
	{name: "cluster", short: "Clusters", operations: []operation{
		{verb: "list", method: http.MethodGet, path: clusters, short: "List clusters",
			answer: listOf([]column{
				{"ID", "id"}, {"NAME", "name"}, {"DISPLAY", "displayName"}, {"TYPE", "clusterType"}, {"PHASE", "phase"},
				{"NODES", "totalNodes"}, {"READY", "readyNodes"}, {"JOBS", "runningJobs"}, {"NAMESPACE", "agentNamespace"},
			})},
		{verb: "get", arguments: takes("id"), method: http.MethodGet, path: clusters + "/{id}", short: "Read a cluster"},
		{verb: "cordon", arguments: takesEach("id"), method: http.MethodPost, path: clusters + "/{id}/cordon",
			short: "Stop new work in a cluster"},
		{verb: "uncordon", arguments: takesEach("id"), method: http.MethodPost, path: clusters + "/{id}/uncordon",
			short: "Let work in a cluster again"},
		{verb: "drain", arguments: takesEach("id"), method: http.MethodPost, path: clusters + "/{id}/drain",
			short: "Stop a cluster's work", note: "Every Job in it stops."},
		{verb: "location", arguments: takes("id"), method: http.MethodPut, path: clusters + "/{id}/location",
			short: "Set where a cluster is (its nodes show it); empty takes it away",
			body:  bodyForm{fields: required("location")}},
		{verb: "undrain", arguments: takesEach("id"), method: http.MethodPost, path: clusters + "/{id}/undrain",
			short: "End a cluster's drain"},
		{verb: "delist", arguments: takesEach("id"), method: http.MethodPost, path: clusters + "/{id}/delist",
			short: "Take a cluster off the list", note: "Users no longer see it."},
		{verb: "restore", arguments: takesEach("id"), method: http.MethodPost, path: clusters + "/{id}/restore",
			short: "Put a delisted cluster back"},
		{verb: "delete", arguments: takes("id"), method: http.MethodPost, path: clusters + "/{id}/delete",
			short: "Delete a cluster", note: "RLark forgets the cluster and everything it keeps of it."},
		{verb: "type", arguments: takes("id", "clusterType"), method: http.MethodPut, path: clusters + "/{id}/cluster-type",
			short: "Set a cluster's type, gpu or robot",
			body:  bodyForm{own: func(args []string) object { return object{"clusterType": args[1]} }}},
		{verb: "display-name", arguments: takes("id", "displayName"), method: http.MethodPut,
			path: clusters + "/{id}/display-name", short: `Set a cluster's display name ("" clears it)`,
			body: bodyForm{own: func(args []string) object { return object{"displayName": args[1]} }}},
		{verb: "node-agents", arguments: takes("id"), method: http.MethodPut, path: clusters + "/{id}/node-agents",
			short: "Declare a cluster's node agents (--data)",
			body: bodyForm{fields: []parameter{
				{path: "enabled", kind: boolField, required: true}, {path: "image"}, {path: "nodeSelector", kind: mapField},
			}},
			note: "The declaration becomes what is given: not enabled removes every node agent of the cluster, another image " +
				"replaces them all, and a nodeSelector or a rollout that is not given goes (then they are on every managed " +
				"node)."},
	}},
	{name: "network", short: "The site network: discovery, scans, public hubs", operations: []operation{
		{verb: "get", method: http.MethodGet, path: siteNetwork,
			short: "The site network: sites, members, what cannot be reached"},
		{verb: "spec", method: http.MethodGet, path: siteNetwork + "/spec",
			short: "What is declared of the site network"},
		{verb: "set-spec", method: http.MethodPut, path: siteNetwork + "/spec",
			short: "Replace declared nodes, names or sites (--file, of network spec -o json)", body: bodyForm{whole: true},
			note: "Each list in the file replaces the declared one whole."},
		{verb: "scan", arguments: takes("site"), method: http.MethodPost, path: siteNetwork + "/sites/{site}/scan",
			short: "Scan a site for machines now", body: bodyForm{id: idField{name: "id"}, fields: optional("id")},
			unasked: "it only looks",
			wait: &waitFor{path: func(s started) string { return siteNetwork + "/sites/" + url.PathEscape(s.args[0]) + "/scan" },
				ending: ending{"phase", succeeded, []string{"Failed", "TimedOut"}}}},
		{verb: "scan-status", arguments: takes("site"), method: http.MethodGet,
			path: siteNetwork + "/sites/{site}/scan", short: "A site's latest scan"},
		{verb: "overview", method: http.MethodGet, path: "/api/v1/network/overview",
			short: "The nodes' network as observability measured it (the Gateway's --network-observability)",
			query: optional("cluster", "node")},
		{verb: "paths", method: http.MethodGet, path: "/api/v1/network/paths", short: "The measured paths between nodes",
			query: optional("snapshotId", "cluster", "node", "cursor", "limit", "transport", "state", "source",
				"destination", "sort", "order"),
			answer: listOf(nil)},
		{verb: "path-samples", arguments: takes("id"), method: http.MethodGet, path: "/api/v1/network/paths/{id}/samples",
			short: "A path's samples over time", query: optional("snapshotId", "rangeSeconds"),
			answer: listAt("points", []column{
				{"START", "windowStart"}, {"END", "windowEnd"}, {"BUSINESS", "business"}, {"PROBE", "probe"},
			})},
	}, composites: []composite{(*options).networkRelay, (*options).networkDiscovery}},
	{name: "addon", short: "Add-ons", operations: []operation{
		{verb: "catalog", method: http.MethodGet, path: "/api/v1/addons", short: "The add-ons there are",
			answer: listOf([]column{{"NAME", "name"}, {"VERSION", "version"}, {"DESCRIPTION", "description"}})},
		{verb: "show", arguments: takes("name"), method: http.MethodGet, path: "/api/v1/addons/{name}",
			short: "One add-on of the catalog, with its parameters"},
		{verb: "list", method: http.MethodGet, path: "/api/v1/installed-addons", short: "The installed add-ons",
			query: optional("cluster"),
			answer: listOf([]column{
				{"NAME", "metadata.name"}, {"CLUSTER", "clusterId"}, {"VERSION", "spec.version"}, {"PHASE", "status.phase"},
				{"MESSAGE", "status.message"},
			})},
		{verb: "list-in", arguments: takes("cluster"), method: http.MethodGet, path: clusters + "/{cluster}/addons",
			short: "A cluster's add-ons",
			answer: listOf([]column{
				{"NAME", "metadata.name"}, {"VERSION", "spec.version"}, {"PHASE", "status.phase"}, {"MESSAGE", "status.message"},
			})},
		{verb: "get", arguments: takes("cluster", "name"), method: http.MethodGet, path: clusters + "/{cluster}/addons/{name}",
			short: "Read an installed add-on"},
		{verb: "install", arguments: takes("cluster"), method: http.MethodPost, path: clusters + "/{cluster}/addons",
			short: "Install an add-on",
			body: bodyForm{fields: []parameter{
				{path: "addonName", required: true}, {path: "version", required: true}, {path: "values", kind: mapField},
			}},
			note: "It runs on the cluster's nodes from then on."},
		{verb: "remove", arguments: takesEach("cluster", "name"), method: http.MethodDelete,
			path: clusters + "/{cluster}/addons/{name}", short: "Uninstall an add-on",
			note: "What it runs on the cluster's nodes goes."},
	}, composites: []composite{(*options).addonConfigure}},
	{name: "upgrade", short: "Agent upgrades", operations: []operation{
		{verb: "list", method: http.MethodGet, path: upgradeJobs, short: "List upgrades",
			answer: listOf([]column{
				{"NAME", "metadata.name"}, {"PHASE", "status.phase"}, {"TOTAL", "status.totalClusters"},
				{"DONE", "status.upgradedClusters"}, {"FAILED", "status.failedClusters"}, {"IMAGE", "spec.image"},
			})},
		{verb: "get", arguments: takes("name"), method: http.MethodGet, path: upgradeJobs + "/{name}",
			short: "Read an upgrade"},
		{verb: "create", method: http.MethodPost, path: upgradeJobs, short: "Upgrade the agents of clusters",
			body: bodyForm{
				fields: []parameter{
					{path: "spec.image", required: true}, {path: "spec.clusterNames", kind: listField}, {path: "spec.configPatch"},
					{path: "spec.strategy.concurrency", kind: numberField, value: "1"},
					{path: "spec.strategy.failureTolerate", kind: numberField, value: "0"},
					{path: "spec.strategy.timeoutSeconds", kind: numberField, value: "600"},
					{path: "spec.strategy.autoRollback", kind: boolField, value: "true"},
				},
				everyCluster: "spec.clusterNames",
			},
			note: "The agents of these clusters are replaced by the image's.",
			wait: &waitFor{path: answeredIn(upgradeJobs), ending: ending{"status.phase", succeeded, []string{"Failed"}}}},
		{verb: "delete", arguments: takesEach("name"), method: http.MethodDelete, path: upgradeJobs + "/{name}",
			short: "Delete an upgrade's record"},
	}},
	{name: "certificate", short: "Agent certificates", operations: []operation{
		{verb: "list", method: http.MethodGet, path: agentCertificates, short: "List agent certificates",
			answer: listOf(nil)},
		{verb: "get", arguments: takes("cluster"), method: http.MethodGet, path: agentCertificates + "/{cluster}",
			short: "Read an agent's certificate and key to --out", answer: answerForm{kind: sealedAnswer}},
		{verb: "sign", arguments: takes("cluster"), method: http.MethodPost, path: agentCertificates,
			short:  "Sign an agent's certificate and key to --out",
			body:   bodyForm{own: func(args []string) object { return object{"cluster_id": args[0]} }},
			answer: answerForm{kind: sealedAnswer}, note: "It takes the place of the cluster's stored certificate."},
		{verb: "revoke", method: http.MethodPost, path: "/api/v1/certificates/revoke", short: "Revoke a certificate",
			body: bodyForm{fields: []parameter{
				{path: "cert_type", required: true}, {path: "serial_number", required: true},
				{path: "subject_key_id", required: true}, {path: "reason"},
			}},
			note: "Whoever uses the certificate is cut off."},
	}},
}
