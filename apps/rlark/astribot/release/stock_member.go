package release

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"maps"
	"slices"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	batch "k8s.io/api/batch/v1"
	core "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

//go:embed stock_member_rbac.yaml
var stockMemberRBAC []byte

// stockMemberDefinitions are the stock upgrade executor's RBAC every stock member holds.
var stockMemberDefinitions = func() []*unstructured.Unstructured {
	definitions, err := ParseDefinitions("stock_member_rbac.yaml", stockMemberRBAC)
	if err != nil {
		panic(err)
	}
	return definitions
}()

const stockUpgradeStage = "stock-upgrades"

const stockMemberRBACPath = "apps/rlark/astribot/release/stock_member_rbac.yaml"

const stockPolicyOwner = "rlark.io/stock-policy-cluster-uid"

type stockDeferredError struct{ reason string }

func (e *stockDeferredError) Error() string { return e.reason }

func (r *Run) deferStockMember(name, reason string) Change {
	if r.stockDeferred != nil {
		r.stockDeferred[name] = reason
	}
	return Change{Stage: stockUpgradeStage, What: name + " stock upgrade initialization", DeferredReason: reason}
}

func (r *Run) stockMember(ctx context.Context, name string) (*rlark.Cluster, error) {
	if r.Desired.StockExecutor == "" || r.Tree == nil || !r.Tree.stockUpgradeBootstrap || r.Desired.Clusters[name].Agent == "" {
		return nil, nil
	}
	cluster, err := readCluster(ctx, r.Site.Management, name)
	if err != nil || cluster.Annotations[clusterupgrade.DriverAnnotation] != clusterupgrade.DriverStock {
		return nil, err
	}
	if cluster.DeletionTimestamp != nil {
		return nil, fmt.Errorf("stock member %s has no current Cluster identity", name)
	}
	if err := clusterupgrade.ValidateStockTarget(cluster); err != nil {
		return nil, err
	}
	if err := clusterupgrade.ValidateExecutorImage(r.Desired.StockExecutor); err != nil {
		return nil, err
	}
	return &cluster, nil
}

// stockPlan is what a stock member lacks of its upgrade configuration: its policy (nil when it has none), its
// rollback state, and the executor's RBAC. policyForbidden is a release identity whose Role predates reading the
// policy: the release's member RBAC grants it first.
type stockPlan struct {
	policy          *core.ConfigMap
	policyForbidden bool
	stateMissing    bool
	roles           []stockRBACChange
}

// policyStale: the member has no policy, or the release's own policy names another executor; one made otherwise stays.
func (p stockPlan) policyStale(executor string) bool {
	return p.policy == nil || p.policy.Annotations[stockPolicyOwner] != "" && p.policy.Data["executorImage"] != executor
}

// readStockPlan is read by the plan and again under the lease before the member is initialized.
func (r *Run) readStockPlan(ctx context.Context, name string, cluster *rlark.Cluster) (stockPlan, error) {
	configs := r.Site.Members[name].CoreV1().ConfigMaps(agentNamespace)
	var plan stockPlan
	policy, err := configs.Get(ctx, clusterupgrade.PolicyConfigMap, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
	case err != nil:
		return stockPlan{policyForbidden: apierrors.IsForbidden(err)}, err
	default:
		if err := checkStockPolicy(policy, cluster); err != nil {
			return stockPlan{}, err
		}
		plan.policy = policy
	}
	_, err = configs.Get(ctx, clusterupgrade.StockStateName, metav1.GetOptions{})
	if plan.stateMissing = apierrors.IsNotFound(err); err != nil && !plan.stateMissing {
		return stockPlan{}, err
	}
	plan.roles, err = stockRBACChanges(ctx, r.Site.MemberDefinitions[name], stockMemberDefinitions, cluster.UID)
	return plan, err
}

// stockUpgradeChanges are what the stock upgrade stage changes of every member.
func (r *Run) stockUpgradeChanges(ctx context.Context, _ State) ([]Change, error) {
	var changes []Change
	for _, name := range slices.Sorted(maps.Keys(r.Site.MemberDefinitions)) {
		member, err := r.stockChanges(ctx, name)
		if err != nil {
			return nil, err
		}
		changes = append(changes, member...)
	}
	return changes, nil
}

func (r *Run) stockChanges(ctx context.Context, name string) ([]Change, error) {
	if reason := r.stockDeferred[name]; reason != "" {
		return []Change{r.deferStockMember(name, reason)}, nil
	}
	cluster, err := r.stockMember(ctx, name)
	if err != nil || cluster == nil {
		return nil, err
	}
	executor := r.Desired.StockExecutor
	plan, err := r.readStockPlan(ctx, name, cluster)
	var deferred *stockDeferredError
	switch {
	case plan.policyForbidden:
		return []Change{{Stage: stockUpgradeStage, What: name + " stock member upgrade bootstrap", To: executor}}, nil
	case errors.As(err, &deferred):
		return []Change{r.deferStockMember(name, deferred.Error())}, nil
	case err != nil:
		return nil, err
	}
	var changes []Change
	if plan.policy == nil {
		changes = append(changes, Change{Stage: stockUpgradeStage, What: name + " stock executor policy", To: executor})
	} else if plan.policy.Annotations[stockPolicyOwner] != "" {
		changed(stockUpgradeStage, name+" stock executor policy", plan.policy.Data["executorImage"], executor, &changes)
	}
	if plan.stateMissing {
		changes = append(changes, Change{Stage: stockUpgradeStage, What: name + " stock rollback state", To: "initialized"})
	}
	for _, role := range plan.roles {
		changes = append(changes, Change{Stage: stockUpgradeStage, What: name + " " + definitionName(role.object), To: "as in " + short(r.Tree.Commit)})
	}
	if len(changes) > 0 {
		if err := checkNoActiveStockJob(ctx, r.Site.Members[name]); errors.As(err, &deferred) {
			return []Change{r.deferStockMember(name, deferred.Error())}, nil
		} else if err != nil {
			return nil, err
		}
	}
	return changes, nil
}

func checkStockPolicy(policy *core.ConfigMap, cluster *rlark.Cluster) error {
	owner := policy.Annotations[stockPolicyOwner]
	if policy.Data["mode"] != clusterupgrade.DriverStock || (owner != "" && owner != string(cluster.UID)) || policy.DeletionTimestamp != nil {
		return fmt.Errorf("member %s has an incompatible or differently owned upgrade policy", cluster.Name)
	}
	return clusterupgrade.ValidateExecutorImage(policy.Data["executorImage"])
}

// initializeStockMembers initializes every stock member but those deferred; one busy with an upgrade is deferred.
func (r *Run) initializeStockMembers(ctx context.Context, _ State) error {
	for _, cluster := range slices.Sorted(maps.Keys(r.Site.MemberDefinitions)) {
		if r.stockDeferred[cluster] != "" {
			continue
		}
		err := r.initializeStockMember(ctx, cluster)
		var busy *stockDeferredError
		switch {
		case errors.As(err, &busy):
			r.log.printf("%s", r.deferStockMember(cluster, busy.Error()))
		case err != nil:
			return fmt.Errorf("cluster %s: initialize stock upgrade: %w", cluster, err)
		}
	}
	return nil
}

func (r *Run) initializeStockMember(ctx context.Context, name string) error {
	cluster, err := r.stockMember(ctx, name)
	if err != nil || cluster == nil {
		return err
	}
	check := func(ctx context.Context) error {
		live, err := r.stockMember(ctx, name)
		if err != nil {
			return err
		}
		if live == nil || live.UID != cluster.UID {
			return fmt.Errorf("stock member %s changed during initialization", name)
		}
		return r.checkMemberLease(ctx, name)
	}
	member := r.Site.Members[name]
	plan, err := r.readStockPlan(ctx, name, cluster)
	if err != nil {
		return err
	}
	if len(plan.roles) == 0 && !plan.stateMissing && !plan.policyStale(r.Desired.StockExecutor) {
		return nil
	}
	deployment, _, err := clusterAgent(ctx, member)
	if err != nil {
		return err
	}
	reading, err := deploymentSettled(ctx, member, agentNamespace, deployment.Name, r.Desired.Clusters[name].Agent)
	if err != nil {
		return err
	}
	if reading != "" {
		return &stockDeferredError{reason: "cluster Agent must settle before installing stock upgrade policy: " + reading}
	}
	if err := checkNoActiveStockJob(ctx, member); err != nil {
		return err
	}
	return r.writeStockPlan(ctx, name, cluster.UID, plan, check)
}

// writeStockPlan writes what the member lacks, each write only while check holds.
func (r *Run) writeStockPlan(ctx context.Context, name string, uid types.UID, plan stockPlan, check func(context.Context) error) error {
	executor := r.Desired.StockExecutor
	for _, change := range plan.roles {
		if err := check(ctx); err != nil {
			return err
		}
		var err error
		client := definitionClient(r.Site.MemberDefinitions[name], change.object)
		if change.create {
			_, err = client.Create(ctx, change.object, metav1.CreateOptions{})
		} else {
			_, err = client.Update(ctx, change.object, metav1.UpdateOptions{})
		}
		if err != nil {
			return err
		}
	}
	configs := r.Site.Members[name].CoreV1().ConfigMaps(agentNamespace)
	if plan.stateMissing {
		if err := check(ctx); err != nil {
			return err
		}
		if _, err := configs.Create(ctx, &core.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: clusterupgrade.StockStateName, Namespace: agentNamespace}}, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
			return err
		}
	}
	if !plan.policyStale(executor) {
		return nil
	}
	if err := check(ctx); err != nil {
		return err
	}
	if plan.policy == nil {
		_, err := configs.Create(ctx, &core.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: clusterupgrade.PolicyConfigMap, Namespace: agentNamespace, Annotations: map[string]string{stockPolicyOwner: string(uid)}}, Data: map[string]string{"mode": clusterupgrade.DriverStock, "executorImage": executor}}, metav1.CreateOptions{})
		return err
	}
	plan.policy.Data["executorImage"] = executor
	_, err := configs.Update(ctx, plan.policy, metav1.UpdateOptions{})
	return err
}

func checkNoActiveStockJob(ctx context.Context, member kubernetes.Interface) error {
	jobs, err := member.BatchV1().Jobs(agentNamespace).List(ctx, metav1.ListOptions{LabelSelector: "rlark.io/cluster-upgrade-job"})
	if err != nil {
		return err
	}
	for _, job := range jobs.Items {
		if !slices.ContainsFunc(job.Status.Conditions, func(c batch.JobCondition) bool {
			return c.Status == core.ConditionTrue && (c.Type == batch.JobComplete || c.Type == batch.JobFailed)
		}) {
			return &stockDeferredError{reason: fmt.Sprintf("upgrade Job %s is still active", job.Name)}
		}
	}
	return nil
}
