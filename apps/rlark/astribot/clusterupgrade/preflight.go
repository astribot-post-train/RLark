package clusterupgrade

import (
	"errors"
	"fmt"
	"slices"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
)

const DriverStock = "stock"
const TargetRejected = "TargetRejected"

// RejectedTargetCondition preserves the upstream UpgradeJobCondition's
// human-readable reason. Its type remains a stable value for reconciliation.
func RejectedTargetCondition(cluster, target string, err error) rlark.UpgradeJobCondition {
	return rlark.UpgradeJobCondition{
		Type: TargetRejected, Cluster: cluster, Status: string(rlark.ClusterUpgradeJobFailed),
		Reason: err.Error(), TargetImage: target,
	}
}

// ValidateStockTarget requires an explicit opt-in: the installer would rebuild
// the workloads of an Astribot member that nobody annotated.
func ValidateStockTarget(cluster rlark.Cluster) error {
	if cluster.Spec.NodeAgents != nil {
		return fmt.Errorf("upgrade target %s has managed node Agents and cannot use the stock installer", cluster.Name)
	}
	if cluster.Annotations[DriverAnnotation] != DriverStock {
		return fmt.Errorf("upgrade target %s must explicitly declare %s=%s to use the stock installer", cluster.Name, DriverAnnotation, DriverStock)
	}
	return nil
}

// Preflight stops an Astribot target before the stock installer can run. A
// batch passes while one of its targets can be upgraded.
func Preflight(spec rlark.UpgradeJobSpec, clusters []rlark.Cluster) error {
	plan, err := ParseBatchPlan(spec)
	if err != nil {
		return err
	}
	targets, err := selectTargets(spec, clusters)
	if err != nil {
		return err
	}
	var rejected []error
	for _, name := range targets {
		at := slices.IndexFunc(clusters, func(cluster rlark.Cluster) bool { return cluster.Name == name })
		if at < 0 {
			rejected = append(rejected, fmt.Errorf("upgrade target cluster %s does not exist", name))
		} else if _, err := plan.ForCluster(clusters[at]); err != nil {
			rejected = append(rejected, fmt.Errorf("upgrade target %s: %w", name, err))
		}
	}
	if len(rejected) == len(targets) {
		return errors.Join(rejected...)
	}
	return nil
}

// BatchSelects reports whether the batch asks for the cluster: names win over the selector, as in the upstream controller.
func BatchSelects(spec rlark.UpgradeJobSpec, cluster rlark.Cluster) bool {
	if len(spec.ClusterNames) > 0 {
		return slices.Contains(spec.ClusterNames, cluster.Name)
	}
	if spec.ClusterSelector == nil {
		return true
	}
	selector, err := metav1.LabelSelectorAsSelector(spec.ClusterSelector)
	return err == nil && selector.Matches(labels.Set(cluster.Labels))
}

// selectTargets keeps the names that match no cluster, for Preflight to report.
func selectTargets(spec rlark.UpgradeJobSpec, clusters []rlark.Cluster) ([]string, error) {
	if len(spec.ClusterNames) > 0 {
		return spec.ClusterNames, nil
	}
	if _, err := metav1.LabelSelectorAsSelector(spec.ClusterSelector); err != nil {
		return nil, fmt.Errorf("invalid upgrade cluster selector: %w", err)
	}
	var targets []string
	for _, cluster := range clusters {
		if BatchSelects(spec, cluster) {
			targets = append(targets, cluster.Name)
		}
	}
	if len(targets) == 0 {
		return nil, errors.New("no clusters match the upgrade targets")
	}
	slices.Sort(targets)
	return targets, nil
}
