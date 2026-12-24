package batchplan

import (
	"errors"
	"fmt"
	"slices"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
)

const TargetRejected = "TargetRejected"

// RejectedTargetCondition preserves the upstream UpgradeJobCondition's
// human-readable reason. Its type remains a stable value for reconciliation.
func RejectedTargetCondition(cluster, target string, err error) rlark.UpgradeJobCondition {
	return rlark.UpgradeJobCondition{
		Type: TargetRejected, Cluster: cluster, Status: string(rlark.ClusterUpgradeJobFailed),
		Reason: err.Error(), TargetImage: target,
	}
}

// Preflight stops an Astribot target before the stock installer can run. A
// batch passes while one of its targets can be upgraded.
func Preflight(spec rlark.UpgradeJobSpec, clusters []rlark.Cluster) error {
	plan, err := Parse(spec)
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

// selectTargets keeps the names that match no cluster, for Preflight to report.
func selectTargets(spec rlark.UpgradeJobSpec, clusters []rlark.Cluster) ([]string, error) {
	if len(spec.ClusterNames) > 0 {
		return spec.ClusterNames, nil
	}
	selects, err := selector(spec)
	if err != nil {
		return nil, err
	}
	var targets []string
	for _, cluster := range clusters {
		if selects(cluster) {
			targets = append(targets, cluster.Name)
		}
	}
	if len(targets) == 0 {
		return nil, errors.New("no clusters match the upgrade targets")
	}
	slices.Sort(targets)
	return targets, nil
}

// TargetFor plans one Cluster, and refuses one that the batch does not ask for.
func TargetFor(spec rlark.UpgradeJobSpec, cluster rlark.Cluster) (Target, error) {
	selects, err := selector(spec)
	if err != nil {
		return Target{}, err
	}
	if !selects(cluster) {
		return Target{}, fmt.Errorf("the batch does not ask for cluster %s", cluster.Name)
	}
	plan, err := Parse(spec)
	if err != nil {
		return Target{}, err
	}
	return plan.ForCluster(cluster)
}

// selector tells which clusters the batch asks for: names win over the label selector, and without either it is every
// cluster, as in the upstream controller.
func selector(spec rlark.UpgradeJobSpec) (func(rlark.Cluster) bool, error) {
	if len(spec.ClusterNames) > 0 {
		return func(cluster rlark.Cluster) bool { return slices.Contains(spec.ClusterNames, cluster.Name) }, nil
	}
	if spec.ClusterSelector == nil {
		return func(rlark.Cluster) bool { return true }, nil
	}
	labelSelector, err := metav1.LabelSelectorAsSelector(spec.ClusterSelector)
	if err != nil {
		return nil, fmt.Errorf("invalid upgrade cluster selector: %w", err)
	}
	return func(cluster rlark.Cluster) bool { return labelSelector.Matches(labels.Set(cluster.Labels)) }, nil
}
