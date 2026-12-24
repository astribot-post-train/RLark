// Package nodeagent keeps a cluster's node Agents as the Cluster's spec.nodeAgents declares them: one
// DaemonSet maintained by the cluster Agent, so a Kubernetes Node that joins and matches the selector gets
// its node Agent without anyone creating a workload for it.
package nodeagent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

const (
	// Name names the DaemonSet, its ServiceAccount, ClusterRole and ClusterRoleBinding. It is the name
	// rlarkadm gives its node Agent DaemonSet, so both describe the same workload.
	Name = "rlark-agent-node"
	// HostRun is where a node Agent sees the host's /run. Every runtime socket kubeadm records on a Node
	// lies under /run (containerd, containerd-fleet, containerd-robot, k3s), so one DaemonSet serves all.
	HostRun = "/host/run"
	// CRISocketAnnotation is the runtime socket kubeadm records on each Node it joins.
	CRISocketAnnotation = "kubeadm.alpha.kubernetes.io/cri-socket"

	// ManagedByLabel marks the objects this controller owns. An object of the same name without it was
	// made by someone else (rlarkadm, an operator) and is never changed or deleted here; labelling it hands
	// it over.
	ManagedByLabel = "app.kubernetes.io/managed-by"
	ManagedBy      = "rlark-agent"

	// renderedHashAnnotation is the hash of the spec last rendered into the DaemonSet.
	renderedHashAnnotation = "rlark.io/node-agent-spec-hash"
)

// Connection is how the cluster Agent itself reaches the Server. Its node Agents connect the same way,
// with the same client certificate, so they belong to the same RLark cluster.
type Connection struct {
	AgentType             string
	ServerAddress         string
	ServerHostname        string
	CACert                string
	ClientCert            string
	ClientKey             string
	InsecureSkipTLSVerify bool
	SSHAddress            string
	SSHHostKey            string
}

// Reconciler keeps the node Agent DaemonSet of one cluster.
type Reconciler struct {
	// Management reads the Cluster; the Server grants the cluster Agent read access to its own Cluster only.
	Management  client.Client
	ClusterName string
	// Local writes the DaemonSet and its RBAC in Namespace, the namespace the cluster Agent runs in.
	Local     client.Client
	Namespace string
	// PodName is the cluster Agent's own Pod: its certificate volume, host aliases and image pull secrets
	// are what the node Agents need to reach the Server as it does.
	PodName    string
	Connection Connection
	// LookupHost resolves a name as the cluster Agent does (net.LookupHost).
	LookupHost func(host string) ([]string, error)
}

// Setup watches the Cluster on the management side and the DaemonSet on the local side; either event
// reconciles the whole declaration.
func (r *Reconciler) Setup(managementManager, localManager ctrl.Manager) error {
	if err := ctrl.NewControllerManagedBy(managementManager).
		Named("node-agents-cluster").
		For(&rlarkv1alpha1.Cluster{}, builder.WithPredicates(
			predicate.NewPredicateFuncs(func(o client.Object) bool { return o.GetName() == r.ClusterName }),
			// Status heartbeats do not change the declaration.
			predicate.GenerationChangedPredicate{},
		)).
		Complete(r); err != nil {
		return fmt.Errorf("setup node Agent Cluster watch: %w", err)
	}
	return ctrl.NewControllerManagedBy(localManager).
		Named("node-agents-daemonset").
		For(&appsv1.DaemonSet{}, builder.WithPredicates(
			predicate.NewPredicateFuncs(func(o client.Object) bool { return o.GetNamespace() == r.Namespace && o.GetName() == Name }),
			// Rollout status changes nothing to correct; spec edits and deletion do.
			predicate.GenerationChangedPredicate{},
		)).
		Complete(r)
}

// Reconcile makes the local objects match spec.nodeAgents. A Cluster that never declared node Agents
// leaves them alone, so existing hand-made node Agents keep running until the declaration is made.
func (r *Reconciler) Reconcile(ctx context.Context, _ reconcile.Request) (reconcile.Result, error) {
	var cluster rlarkv1alpha1.Cluster
	if err := r.Management.Get(ctx, client.ObjectKey{Name: r.ClusterName}, &cluster); err != nil {
		return reconcile.Result{}, fmt.Errorf("get Cluster %s: %w", r.ClusterName, err)
	}
	declared := cluster.Spec.NodeAgents
	if declared == nil {
		return reconcile.Result{}, nil
	}
	if !declared.Enabled {
		return reconcile.Result{}, r.remove(ctx)
	}
	if r.PodName == "" || r.Namespace == "" {
		return reconcile.Result{}, errors.New("node Agents need the cluster Agent's POD_NAME and POD_NAMESPACE from the downward API")
	}
	var self corev1.Pod
	if err := r.Local.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: r.PodName}, &self); err != nil {
		return reconcile.Result{}, fmt.Errorf("get the cluster Agent's own Pod: %w", err)
	}
	daemonSet, err := r.Render(declared, &self)
	if err != nil {
		return reconcile.Result{}, err
	}
	if err := r.applyRBAC(ctx); err != nil {
		return reconcile.Result{}, err
	}
	return reconcile.Result{}, r.applyDaemonSet(ctx, daemonSet)
}

// applyRBAC gives the node Agents their identity and what it may do.
func (r *Reconciler) applyRBAC(ctx context.Context) error {
	managed := labels.Set{ManagedByLabel: ManagedBy}
	serviceAccount := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: Name, Namespace: r.Namespace}}
	if err := r.apply(ctx, serviceAccount, func() { serviceAccount.Labels = labels.Merge(serviceAccount.Labels, managed) }); err != nil {
		return err
	}
	clusterRole := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: Name}}
	if err := r.apply(ctx, clusterRole, func() {
		clusterRole.Labels = labels.Merge(clusterRole.Labels, managed)
		clusterRole.Rules = []rbacv1.PolicyRule{
			// The node Agent reads its own Node (runtime socket), writes its machine's in-use
			// annotation on it and reports the Node's Kubernetes events.
			{APIGroups: []string{""}, Resources: []string{"nodes"}, Verbs: []string{"get", "patch"}},
			{APIGroups: []string{""}, Resources: []string{"events"}, Verbs: []string{"list", "watch"}},
		}
	}); err != nil {
		return err
	}
	binding := &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: Name}}
	return r.apply(ctx, binding, func() {
		binding.Labels = labels.Merge(binding.Labels, managed)
		binding.Subjects = []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: Name, Namespace: r.Namespace}}
		binding.RoleRef = rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: Name}
	})
}

func (r *Reconciler) applyDaemonSet(ctx context.Context, daemonSet *appsv1.DaemonSet) error {
	rendered, err := json.Marshal(daemonSet.Spec)
	if err != nil {
		return err
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(rendered))
	existing := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: Name, Namespace: r.Namespace}}
	return r.apply(ctx, existing, func() {
		existing.Labels = labels.Merge(existing.Labels, daemonSet.Labels)
		existing.Annotations = labels.Merge(existing.Annotations, daemonSet.Annotations)
		// The API server fills in what the rendering leaves out, so the stored spec never equals the
		// rendered one. Replace it only when the rendering changed (also when it only dropped something,
		// such as a flag), or the stored spec lacks something rendered or has another node selector; an
		// unchanged declaration then writes nothing.
		sameRendering := existing.Annotations[renderedHashAnnotation] == hash
		hasAllRendered := equality.Semantic.DeepDerivative(daemonSet.Spec, existing.Spec)
		sameNodes := equality.Semantic.DeepEqual(daemonSet.Spec.Template.Spec.NodeSelector, existing.Spec.Template.Spec.NodeSelector)
		if !sameRendering || !hasAllRendered || !sameNodes {
			existing.Spec = daemonSet.Spec
			metav1.SetMetaDataAnnotation(&existing.ObjectMeta, renderedHashAnnotation, hash)
		}
	})
}

var errNotManaged = errors.New("exists and is not managed by the cluster Agent")

// apply creates obj or updates it with mutate, refusing an object someone else made.
func (r *Reconciler) apply(ctx context.Context, obj client.Object, mutate func()) error {
	result, err := controllerutil.CreateOrUpdate(ctx, r.Local, obj, func() error {
		if obj.GetResourceVersion() != "" && obj.GetLabels()[ManagedByLabel] != ManagedBy {
			return fmt.Errorf("%T %s %w; label it %s=%s to hand it over",
				obj, client.ObjectKeyFromObject(obj), errNotManaged, ManagedByLabel, ManagedBy)
		}
		mutate()
		return nil
	})
	if err != nil {
		return err
	}
	if result != controllerutil.OperationResultNone {
		log.FromContext(ctx).Info("node Agent object "+string(result), "kind", fmt.Sprintf("%T", obj), "name", obj.GetName())
	}
	return nil
}

// remove deletes the objects this controller owns. Objects someone else made stay.
func (r *Reconciler) remove(ctx context.Context) error {
	for _, obj := range []client.Object{
		&appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: Name, Namespace: r.Namespace}},
		&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: Name}},
		&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: Name}},
		&corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: Name, Namespace: r.Namespace}},
	} {
		if err := r.Local.Get(ctx, client.ObjectKeyFromObject(obj), obj); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return err
		}
		if obj.GetLabels()[ManagedByLabel] != ManagedBy {
			continue
		}
		if err := r.Local.Delete(ctx, obj); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("delete %T %s: %w", obj, obj.GetName(), err)
		}
		log.FromContext(ctx).Info("node Agent object deleted", "kind", fmt.Sprintf("%T", obj), "name", obj.GetName())
	}
	return nil
}

// HostRunSocket is the node Agent's path to the runtime socket a Node records in CRISocketAnnotation.
func HostRunSocket(node *corev1.Node) (string, error) {
	recorded := node.Annotations[CRISocketAnnotation]
	if recorded == "" {
		return "", fmt.Errorf("node %s has no %s annotation; pass --containerd-socket", node.Name, CRISocketAnnotation)
	}
	path := strings.TrimPrefix(recorded, "unix://")
	for _, prefix := range []string{"/run/", "/var/run/"} {
		if rest, ok := strings.CutPrefix(path, prefix); ok {
			return HostRun + "/" + rest, nil
		}
	}
	return "", fmt.Errorf("node %s runtime socket %q is not under /run; pass --containerd-socket", node.Name, recorded)
}

// serverAliases are the Server's names in the cluster Agent's connection (its address and its SSH address) with the
// IPv4 address each resolves to here.
func (r *Reconciler) serverAliases() ([]corev1.HostAlias, error) {
	var hosts []string
	if server, err := url.Parse(r.Connection.ServerAddress); err == nil && server.Hostname() != "" {
		hosts = append(hosts, server.Hostname())
	}
	if ssh := r.Connection.SSHAddress; ssh != "" {
		if host, _, err := net.SplitHostPort(ssh[strings.LastIndex(ssh, "@")+1:]); err == nil {
			hosts = append(hosts, host)
		}
	}
	var aliases []corev1.HostAlias
	for _, host := range hosts {
		aliased := slices.ContainsFunc(aliases, func(a corev1.HostAlias) bool { return slices.Contains(a.Hostnames, host) })
		if net.ParseIP(host) != nil || aliased {
			continue
		}
		addresses, err := r.LookupHost(host)
		if err != nil {
			return nil, fmt.Errorf("resolve %s for the node Agents: %w", host, err)
		}
		i := slices.IndexFunc(addresses, func(a string) bool { return net.ParseIP(a).To4() != nil })
		if i < 0 {
			return nil, fmt.Errorf("%s resolves to no IPv4 address for the node Agents (%v)", host, addresses)
		}
		aliases = append(aliases, corev1.HostAlias{IP: addresses[i], Hostnames: []string{host}})
	}
	return aliases, nil
}
