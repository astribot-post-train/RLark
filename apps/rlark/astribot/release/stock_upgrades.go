package release

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/stockupgrade"
)

// stockUpgradeStage is the stage whose deferrals are logged from its act too, outside Run.changes.
const stockUpgradeStage = "stock-upgrades"

// stockPlan is what the member lacks of its stock upgrade configuration; nil where the run does not configure it: the
// run has no tree, whose release names the executor and the agent, or the Cluster does not name the stock driver.
func (r *Run) stockPlan(ctx context.Context, name string) (*stockupgrade.Plan, error) {
	if r.Tree == nil {
		return nil, nil
	}
	member := stockupgrade.Member{
		Name: name, Management: r.Site.Management, Core: r.Site.Members[name], Definitions: r.Site.MemberDefinitions[name],
	}
	return member.Read(ctx, r.Desired.StockExecutor)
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

// stockChanges are what the stage changes of a member, or that it is deferred, which stays so for the rest of a run.
func (r *Run) stockChanges(ctx context.Context, name string) ([]Change, error) {
	if reason := r.progress.stockDeferred[name]; reason != "" {
		return []Change{r.deferStockMember(name, reason)}, nil
	}
	changes, err := r.stockPlanChanges(ctx, name)
	var deferred *stockupgrade.Deferred
	if errors.As(err, &deferred) {
		return []Change{r.deferStockMember(name, deferred.Reason)}, nil
	}
	return changes, err
}

// stockPlanChanges say in the plan already that a member is busy with an upgrade; its writing asks again.
func (r *Run) stockPlanChanges(ctx context.Context, name string) ([]Change, error) {
	plan, err := r.stockPlan(ctx, name)
	if err != nil || plan == nil {
		return nil, err
	}
	var changes []Change
	for _, change := range plan.Changes(short(r.Tree.Commit)) {
		changes = append(changes, Change{What: name + " " + change.What, From: change.From, To: change.To})
	}
	if len(changes) == 0 {
		return nil, nil
	}
	return changes, stockupgrade.CheckNoActiveJob(ctx, r.Site.Members[name])
}

// deferStockMember leaves the member out of the stage for the rest of the walk.
func (r *Run) deferStockMember(name, reason string) Change {
	r.progress.stockDeferred[name] = reason
	return Change{Stage: stockUpgradeStage, What: name + " stock upgrade initialization", DeferredReason: reason}
}

// initializeStockMembers initializes every stock member but those deferred; one busy with an upgrade is deferred.
func (r *Run) initializeStockMembers(ctx context.Context, _ State) error {
	for _, cluster := range slices.Sorted(maps.Keys(r.Site.MemberDefinitions)) {
		if r.progress.stockDeferred[cluster] != "" {
			continue
		}
		err := r.initializeStockMember(ctx, cluster)
		var busy *stockupgrade.Deferred
		switch {
		case errors.As(err, &busy):
			r.log.printf("%s", r.deferStockMember(cluster, busy.Reason))
		case err != nil:
			return fmt.Errorf("cluster %s: initialize stock upgrade: %w", cluster, err)
		}
	}
	return nil
}

// initializeStockMember writes what the member lacks once its cluster agent is the release's and no upgrade runs.
func (r *Run) initializeStockMember(ctx context.Context, name string) error {
	plan, err := r.stockPlan(ctx, name)
	if err != nil || plan == nil || plan.Empty() {
		return err
	}
	member := r.Site.Members[name]
	deployment, _, err := clusterupgrade.ClusterAgent(ctx, member.AppsV1().Deployments(agentNamespace))
	if err != nil {
		return err
	}
	reading, err := deploymentSettled(ctx, member, agentNamespace, deployment.Name, r.Desired.Clusters[name].Agent)
	if err != nil {
		return err
	}
	if reading != "" {
		return &stockupgrade.Deferred{Reason: "cluster Agent must settle before installing stock upgrade policy: " + reading}
	}
	if err := stockupgrade.CheckNoActiveJob(ctx, member); err != nil {
		return err
	}
	return plan.Write(ctx, r.memberLease(name))
}

// reportStockDeferred says which members the finished run has left for a later one, if there are any.
func (r *Run) reportStockDeferred() bool {
	deferred := r.progress.stockDeferred
	if len(deferred) == 0 {
		return false
	}
	r.log.printf("release %s: stock upgrade configuration deferred on %d member(s)", r.Name, len(deferred))
	for _, name := range slices.Sorted(maps.Keys(deferred)) {
		r.log.printf("  %s: %s", name, deferred[name])
	}
	return true
}
