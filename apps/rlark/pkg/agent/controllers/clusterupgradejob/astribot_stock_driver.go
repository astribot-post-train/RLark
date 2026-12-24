package clusterupgradejob

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

// lockedStockDriver runs the upstream installer under the member's Lease; the Job itself writes rlark-state.
type lockedStockDriver struct{ *policyDriver }

func (d lockedStockDriver) StateStore() StateStore { return stockState{d.client} }

func (d lockedStockDriver) StartUpgrade(ctx context.Context, child *rlarkv1alpha1.ClusterUpgradeJob, rollbackImage, configRef string) (string, error) {
	job := d.upgradeJob(rollbackImage, configRef)
	clusterupgrade.ConfigureLockedStock(job, string(child.UID), child.Spec.ConfigPatch == "")
	return d.startJob(ctx, job)
}

// CheckJobResult judges an attempt whose Job is gone by rlark-state, which counts only when this attempt wrote it.
func (d lockedStockDriver) CheckJobResult(ctx context.Context, jobName string) (*JobResult, error) {
	result, err := d.policyDriver.CheckJobResult(ctx, jobName)
	if err != nil || result.Status != JobStatusNotFound {
		return result, err
	}
	var record corev1.ConfigMap
	if err := d.client.Get(ctx, stockStateKey, &record); client.IgnoreNotFound(err) != nil {
		return &JobResult{Status: JobStatusFailed, ExitCode: -1, Message: fmt.Sprintf("get state: %v", err)}, nil
	}
	target, recorded := d.child.Spec.Image, record.Data["image"]
	if target != "" && recorded == target && record.Data[clusterupgrade.StockAttemptKey] == string(d.child.UID) {
		log.FromContext(ctx).Info("state image matches spec target, upgrade succeeded", "image", recorded)
		return &JobResult{Status: JobStatusSucceeded}, nil
	}
	log.FromContext(ctx).Info("state image does not match observed target, upgrade failed", "state", recorded, "observed", target)
	return &JobResult{Status: JobStatusFailed, ExitCode: -1}, nil
}

// stockState reads rlark-state, the member's record of its last stock upgrade.
type stockState struct{ client client.Reader }

var stockStateKey = client.ObjectKey{Namespace: StateStoreNamespace, Name: StateStoreName}

func (s stockState) Get(ctx context.Context) (*ClusterState, error) {
	var record corev1.ConfigMap
	if err := s.client.Get(ctx, stockStateKey, &record); err != nil {
		return nil, err
	}
	return &ClusterState{Image: record.Data["image"], DeployConfig: record.Data["deploy-config"]}, nil
}
