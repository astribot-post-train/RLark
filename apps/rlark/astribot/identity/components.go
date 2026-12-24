package identity

import (
	"fmt"
	"net/url"

	rbacv1 "k8s.io/api/rbac/v1"
)

// RootContext is the context of kcp's root workspace in kcp's administrator kubeconfig. The tokens
// are signed for that workspace and good in it only.
const RootContext = "root"

// Namespace holds the RLark components' accounts in kcp.
const Namespace = "rlark-system"

// StationNamespace holds Station's accounts in kcp.
const StationNamespace = "station-system"

// StationOperatorNamespace holds the station operator's accounts, in kcp and in the member clusters, and its scope.
const StationOperatorNamespace = "station-operator"

// Server is kcp's address for the components: the administrator's, or override's scheme and host with
// the administrator's path (the root workspace's).
func Server(admin, override string) (string, error) {
	if override == "" {
		return admin, nil
	}
	a, err := url.Parse(admin)
	if err != nil {
		return "", err
	}
	o, err := url.Parse(override)
	if err != nil || o.Scheme == "" || o.Host == "" {
		return "", fmt.Errorf("kcp server %q: want scheme://host:port", override)
	}
	a.Scheme, a.Host = o.Scheme, o.Host
	return a.String(), nil
}

// RLark are RLark's own clients of the management plane.
func RLark() []Component {
	return []Component{
		{
			// The server forwards the requests of administrators' certificates as itself and those of
			// agents as the agents' ServiceAccounts: it holds what an administrator holds in the workspace.
			Name: "rlark-server", Namespace: Namespace, ServiceAccount: "rlark-server",
			ClusterRole: "cluster-admin",
		},
		{
			Name: "rlark-controller-manager", Namespace: Namespace, ServiceAccount: "rlark-controller-manager",
			Rules: controllerManagerRules,
		},
		{
			Name: "rlark-gateway", Namespace: Namespace, ServiceAccount: "rlark-gateway",
			Rules: gatewayRules,
		},
		{
			// The release command (rlarkctl release apply) on the management machine: it writes the
			// release's definitions and reads what a release is checked against.
			Name: "rlark-release", Namespace: Namespace, ServiceAccount: "rlark-release",
			Rules: releaseRules,
		},
	}
}

// RLarkSecretName is the Secret holding an RLark component's credential in rlarkadm's Kubernetes mode.
func RLarkSecretName(c Component) string { return c.Name + "-kcp" }

// Station are Station's clients of the management plane. Their accounts and permissions are
// Station's own (astribot/station/deploy/management-rbac.yaml); only their tokens are issued here.
func Station() []Component {
	return []Component{
		{Name: "station-api", Namespace: StationNamespace, ServiceAccount: "station-api"},
		{Name: "station-controller", Namespace: StationNamespace, ServiceAccount: "station-controller"},
	}
}

// StationOperator accounts receive only the bindings from the companion release manifest.
func StationOperator() []Component {
	return []Component{
		{Name: "station-operator-gateway", Namespace: StationOperatorNamespace, ServiceAccount: "gateway"},
		{Name: "station-operator-dispatcher", Namespace: StationOperatorNamespace, ServiceAccount: "dispatcher"},
	}
}

var (
	read = []string{"get", "list", "watch"}
	rw   = []string{"get", "list", "watch", "create", "update", "patch", "delete"}
)

// allow lets a component do verbs on resources of an API group.
func allow(group string, verbs []string, resources ...string) rbacv1.PolicyRule {
	return rbacv1.PolicyRule{APIGroups: []string{group}, Resources: resources, Verbs: verbs}
}

// The controller-manager's permissions, from what it reads and writes. Its replication
// applies whatever a declaration names, which today is Secrets and ConfigMaps.
var controllerManagerRules = []rbacv1.PolicyRule{
	allow("rlinf.io", rw, "jobs", "workflows", "tasks", "nodes", "clusters", "domains", "domainpeers"),
	// addons: whether a Job's cluster has RDMA cards, and their environment (job/astribot_rdma.go).
	allow("rlinf.io", read, "pods", "addons"),
	allow("rlinf.io", []string{"update", "patch"}, "jobs/status", "workflows/status", "tasks/status", "nodes/status", "clusters/status", "domains/status",
		"jobs/finalizers", "workflows/finalizers"),
	allow("rlinf.io", []string{"get", "list", "watch", "update"}, "upgradejobs"),
	allow("rlinf.io", []string{"update", "patch"}, "upgradejobs/status", "upgradejobs/finalizers"),
	allow("rlinf.io", []string{"get", "list", "watch", "create", "delete"}, "clusterupgradejobs"),
	allow("rlinf.io", []string{"get"}, "clusterupgradejobs/status"),
	allow("", rw, "secrets", "configmaps"),
	allow("", read, "namespaces"),
	allow("coordination.k8s.io", rw, "leases"),
	{APIGroups: []string{"", "events.k8s.io"}, Resources: []string{"events"}, Verbs: []string{"create", "patch"}},
}

// The release command's permissions (apps/rlark/astribot/release): the definitions of a release's tree (CRDs and
// Station's management RBAC, which it can only write holding what they grant: escalate and bind); the objects a
// release writes as the Gateway writes them (an Addon and its Package, a cluster's node agents, a standing Job);
// what its checks read; the record of the release the site runs; its credentials for the member clusters; and its
// lease.
var releaseRules = []rbacv1.PolicyRule{
	allow("apiextensions.k8s.io", []string{"get", "list", "create", "update", "patch"}, "customresourcedefinitions"),
	allow("rbac.authorization.k8s.io", []string{"get", "list", "create", "update", "patch", "escalate", "bind"},
		"clusterroles", "clusterrolebindings", "roles", "rolebindings"),
	allow("", []string{"get", "list", "create", "update", "patch"}, "serviceaccounts", "namespaces"),
	allow("rlinf.io", []string{"get", "list", "watch", "create", "update"}, "clusters", "addons", "jobs"),
	allow("rlinf.io", read, "nodes"),
	allow("station.rlark.io", read, "sitenetworks", "networkenrollments"),
	// Addon Packages and the record of the release the site runs (rlark-system/rlark-release-current).
	allow("", []string{"get", "create", "update"}, "configmaps"),
	// The release's credentials for the member clusters (rlark-release-member-credentials).
	allow("", []string{"get", "list", "create", "update"}, "secrets"),
	allow("coordination.k8s.io", rw, "leases"),
}

// The gateway's permissions: the API it serves over RLark's and Station's objects.
var gatewayRules = []rbacv1.PolicyRule{
	allow("rlinf.io", append(rw, "deletecollection"), "jobs", "workflows", "domains", "nodes", "tasks", "pods", "clusters", "addons"),
	allow("rlinf.io", []string{"get", "list", "create", "delete"}, "upgradejobs"),
	// A new cluster is made, and a machine joined over SSH, by the Gateway, which records how it goes (ClusterProvision, NodeJoin).
	allow("rlinf.io", rw, "clusterprovisions", "clusterprovisions/status", "nodejoins", "nodejoins/status"),
	allow("", append(rw, "deletecollection"), "secrets", "configmaps"),
	// The namespaces of the member clusters' credentials a new cluster's are written into.
	allow("", []string{"get", "create"}, "namespaces"),
	allow("station.rlark.io", rw, "networkenrollments", "nodeoperations", "nodeadmissions", "nodeclasses", "machines", "sitenetworks"),
	// The robot model catalog: the console lists models with their reference counts and deletes unreferenced
	// ones. Models enter only by applying them to the management API, so no create or update here.
	allow("station.rlark.io", []string{"get", "list", "delete"}, "robotmodels"),
}
