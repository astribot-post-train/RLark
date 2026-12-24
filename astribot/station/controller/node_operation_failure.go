package controller

import (
	"context"
	"errors"
	"net"
	"net/http"
	"slices"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// apiUnanswered says whether a request to a cluster's API got no answer, or only the API's own failure (5xx, throttled).
func apiUnanswered(err error) bool {
	var status apierrors.APIStatus
	if errors.As(err, &status) {
		return status.Status().Code >= http.StatusInternalServerError || status.Status().Code == http.StatusTooManyRequests
	}
	return apiUnreachable(err)
}

func apiUnreachable(err error) bool {
	var netErr net.Error
	return errors.Is(err, context.DeadlineExceeded) || errors.As(err, &netErr)
}

// memberClusterUnreachable separates a member API that cannot be reached from
// a stage that failed for another reason. Without this distinction the
// operation message would send an administrator to controller logs while the
// real cause is an offline cluster or an API endpoint on the node itself.
// The removal and verify stages wait on the member API; a Join's others use SSH.
func memberClusterUnreachable(stage string, err error) bool {
	asksMember := slices.Contains(stagesOfKind[kindRemove], stage) || slices.Contains(verifyStages, stage)
	return asksMember && apiUnreachable(err)
}

func nodeOperationFailureCondition(stage string, err error) (string, string) {
	if problem := machineProblem(err); problem != "" {
		return problem, "Node operation stage " + stage + " could not log in to the machine: " + err.Error()
	}
	if memberClusterUnreachable(stage, err) {
		return "MemberClusterUnreachable", "Node operation stage " + stage + " could not reach the member cluster API before the timeout. " +
			"The cluster, its API endpoint, or its credentials may be offline; retry once the cluster is reachable."
	}
	if busy, ok := errors.AsType[VendorBusyError](err); ok {
		return "VendorBusy", string(busy)
	}
	switch {
	case errors.Is(err, ErrRejoinStateUnavailable):
		return "RejoinStateUnavailable", err.Error()
	case errors.Is(err, ErrInstallerFailed):
		return "InstallerFailed", err.Error()
	case errors.Is(err, ErrNodeIdentityChanged):
		return "NodeIdentityChanged", "Node UID changed or the target Node is deleting; no different Node was modified. " +
			"If the node's record shows a conflict, delete the record and the node registers again."
	case errors.Is(err, ErrNodeDrainBlocked):
		return "DrainBlocked", err.Error()
	case errors.Is(err, ErrNodeStageUnavailable):
		return "PrerequisiteUnavailable", "A required node-operation integration or permission is not configured."
	case errors.Is(err, ErrNodeDeclaredInSiteNetwork):
		return "DeclaredInSiteNetwork", err.Error()
	case errors.Is(err, ErrNodeAlreadyConfigured):
		return "NodeAlreadyConfigured", "The target already has Kubernetes configuration; automatic adoption is not allowed."
	default:
		return "StageFailed", "Node operation stage " + stage + " failed; inspect controller logs and current Node state before retrying."
	}
}
