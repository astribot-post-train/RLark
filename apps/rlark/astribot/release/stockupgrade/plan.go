// Package stockupgrade gives the member clusters upgraded by the stock driver what those upgrades run by: the policy
// that names their executor, the state they roll back to and the executor's RBAC.
package stockupgrade

import (
	"context"
	"fmt"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/declared"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	core "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

const policyOwner = "rlark.io/stock-policy-cluster-uid"

// Deferred is why a member is left as it is for a later run.
type Deferred struct{ Reason string }

func (e *Deferred) Error() string { return e.Reason }

// Member is a member cluster and the management plane that names its upgrade driver.
type Member struct {
	Name       string
	Management dynamic.Interface
	Core       kubernetes.Interface
	// Definitions is the member's plane its RBAC is written into.
	Definitions dynamic.Interface
}

// Plan is what a member lacks of its upgrade configuration.
type Plan struct {
	member     Member
	clusterUID types.UID
	// executor is the image the release's policy names; policy the one the member has, nil when it has none.
	executor     string
	policy       *core.ConfigMap
	stateMissing bool
	roles        []rbacChange
}

// Change is one thing a plan changes.
type Change struct{ What, From, To string }

// Read is what the member lacks for the release's executor image; nil when its Cluster does not name the stock driver.
func (m Member) Read(ctx context.Context, executor string) (*Plan, error) {
	cluster, err := m.cluster(ctx)
	if err != nil || cluster == nil {
		return nil, err
	}
	if err := clusterupgrade.ValidatePinnedImage(executor); err != nil {
		return nil, err
	}
	plan := &Plan{member: m, clusterUID: cluster.UID, executor: executor}
	configs := m.Core.CoreV1().ConfigMaps(clusterupgrade.Namespace)
	policy, err := configs.Get(ctx, clusterupgrade.PolicyConfigMap, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
	case err != nil:
		return nil, err
	default:
		if err := checkPolicy(policy, cluster); err != nil {
			return nil, err
		}
		plan.policy = policy
	}
	_, err = configs.Get(ctx, clusterupgrade.StockStateName, metav1.GetOptions{})
	if plan.stateMissing = apierrors.IsNotFound(err); err != nil && !plan.stateMissing {
		return nil, err
	}
	plan.roles, err = rbacChanges(ctx, m.Definitions, cluster.UID)
	return plan, err
}

// cluster is the member's Cluster; nil when it does not name the stock driver.
func (m Member) cluster(ctx context.Context) (*rlark.Cluster, error) {
	cluster, err := typedobject.Get[rlark.Cluster](ctx, m.Management.Resource(stationidentity.RLarkClusterGVR), m.Name)
	if err != nil || cluster.Annotations[clusterupgrade.DriverAnnotation] != clusterupgrade.DriverStock {
		return nil, err
	}
	if cluster.DeletionTimestamp != nil {
		return nil, fmt.Errorf("stock member %s has no current Cluster identity", m.Name)
	}
	if err := clusterupgrade.ValidateStockTarget(cluster); err != nil {
		return nil, err
	}
	return &cluster, nil
}

func checkPolicy(policy *core.ConfigMap, cluster *rlark.Cluster) error {
	owner := policy.Annotations[policyOwner]
	ofAnother := owner != "" && owner != string(cluster.UID)
	if ofAnother || policy.Data["mode"] != clusterupgrade.DriverStock || policy.DeletionTimestamp != nil {
		return fmt.Errorf("member %s has an incompatible or differently owned upgrade policy", cluster.Name)
	}
	return clusterupgrade.ValidatePinnedImage(policy.Data["executorImage"])
}

// policyStale: the member has no policy, or the release's own policy names another executor. A policy without an owner
// is not of a release's making and stays as it is.
func (p *Plan) policyStale() bool {
	if p.policy == nil {
		return true
	}
	ours := p.policy.Annotations[policyOwner] != ""
	return ours && p.policy.Data["executorImage"] != p.executor
}

// Empty: the member has all of its configuration.
func (p *Plan) Empty() bool { return !p.policyStale() && !p.stateMissing && len(p.roles) == 0 }

// Changes are what Write changes; the RBAC is as commit, the release's, states it.
func (p *Plan) Changes(commit string) []Change {
	var changes []Change
	if p.policyStale() {
		from := ""
		if p.policy != nil {
			from = p.policy.Data["executorImage"]
		}
		changes = append(changes, Change{What: "stock executor policy", From: from, To: p.executor})
	}
	if p.stateMissing {
		changes = append(changes, Change{What: "stock rollback state", To: "initialized"})
	}
	for _, role := range p.roles {
		changes = append(changes, Change{What: declared.Name(role.object), To: "as in " + commit})
	}
	return changes
}

// Write writes what the member lacks. Each write is made only while held says the run still holds the member's lease
// and the Cluster is the one the plan was read of.
func (p *Plan) Write(ctx context.Context, held func(context.Context) error) error {
	check := func(ctx context.Context) error {
		live, err := p.member.cluster(ctx)
		if err != nil {
			return err
		}
		if live == nil || live.UID != p.clusterUID {
			return fmt.Errorf("stock member %s changed during initialization", p.member.Name)
		}
		return held(ctx)
	}
	for _, role := range p.roles {
		if err := check(ctx); err != nil {
			return err
		}
		if err := role.write(ctx, p.member.Definitions); err != nil {
			return err
		}
	}
	configs := p.member.Core.CoreV1().ConfigMaps(clusterupgrade.Namespace)
	if p.stateMissing {
		if err := check(ctx); err != nil {
			return err
		}
		state := &core.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: clusterupgrade.StockStateName, Namespace: clusterupgrade.Namespace}}
		if _, err := configs.Create(ctx, state, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
			return err
		}
	}
	if !p.policyStale() {
		return nil
	}
	if err := check(ctx); err != nil {
		return err
	}
	return p.writePolicy(ctx)
}

func (p *Plan) writePolicy(ctx context.Context) error {
	configs := p.member.Core.CoreV1().ConfigMaps(clusterupgrade.Namespace)
	if p.policy != nil {
		p.policy.Data["executorImage"] = p.executor
		_, err := configs.Update(ctx, p.policy, metav1.UpdateOptions{})
		return err
	}
	policy := &core.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: clusterupgrade.PolicyConfigMap, Namespace: clusterupgrade.Namespace, Annotations: map[string]string{policyOwner: string(p.clusterUID)}},
		Data:       map[string]string{"mode": clusterupgrade.DriverStock, "executorImage": p.executor},
	}
	_, err := configs.Create(ctx, policy, metav1.CreateOptions{})
	return err
}

// CheckNoActiveJob defers a member whose upgrade Job still runs.
func CheckNoActiveJob(ctx context.Context, member kubernetes.Interface) error {
	jobs, err := member.BatchV1().Jobs(clusterupgrade.Namespace).List(ctx, metav1.ListOptions{LabelSelector: "rlark.io/cluster-upgrade-job"})
	if err != nil {
		return err
	}
	for _, job := range jobs.Items {
		if !clusterupgrade.JobTerminal(&job) {
			return &Deferred{Reason: fmt.Sprintf("upgrade Job %s is still active", job.Name)}
		}
	}
	return nil
}
