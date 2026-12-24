package memberlease

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	authv1 "k8s.io/api/authentication/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

const (
	BrokerAudience = "rlark-node-agent-upgrade"
	ChildUIDLabel  = "rlark.io/cluster-upgrade-job-uid"
	// ExecutorContainer is what the upstream driver names the container of an upgrade Job.
	ExecutorContainer = "upgrade"

	JobServiceAccount      = "rlark-upgrade"
	StockJobServiceAccount = "rlark-agent"
)

var (
	ErrUnverifiedExecutor = errors.New("upgrade executor identity could not be verified")
	ErrUntrustedImage     = errors.New("upgrade image does not match the trusted member upgrade executor")
)

// JobName is unique for one management ClusterUpgradeJob UID.
func JobName(childUID string) string { return "upgrade-attempt-" + childUID }

func LockedStockJobName(childUID string) string { return "stock-upgrade-attempt-" + childUID }

type ExecutorIdentity struct {
	ChildUID, ChildName, PodName, PodUID string
}

// ApprovedExecutor is what the member's administrator lets run an attempt.
type ApprovedExecutor struct {
	Image, JobName, ServiceAccount string
}

func ImageOnlyExecutor(image, childUID string) ApprovedExecutor {
	return ApprovedExecutor{image, JobName(childUID), JobServiceAccount}
}

func LockedStockExecutor(image, childUID string) ApprovedExecutor {
	return ApprovedExecutor{image, LockedStockJobName(childUID), StockJobServiceAccount}
}

// readExecutor returns the live Pod and Job of identity, or refuses them when they are not the approved executor.
func readExecutor(ctx context.Context, member kubernetes.Interface, identity ExecutorIdentity,
	approved ApprovedExecutor) (*corev1.Pod, *batchv1.Job, error) {
	pod, err := member.CoreV1().Pods(apis.Namespace).Get(ctx, identity.PodName, metav1.GetOptions{})
	if err != nil {
		return nil, nil, err
	}
	owner := controllingJob(pod, approved.JobName)
	livePod := pod.DeletionTimestamp == nil && string(pod.UID) == identity.PodUID &&
		pod.Spec.ServiceAccountName == approved.ServiceAccount
	if !livePod || owner == nil {
		return nil, nil, ErrUnverifiedExecutor
	}
	runsApprovedImage := slices.ContainsFunc(pod.Spec.Containers, func(c corev1.Container) bool {
		return c.Name == ExecutorContainer && c.Image == approved.Image
	})
	if !runsApprovedImage {
		return nil, nil, fmt.Errorf("%w: %w", ErrUnverifiedExecutor, ErrUntrustedImage)
	}
	job, err := member.BatchV1().Jobs(apis.Namespace).Get(ctx, owner.Name, metav1.GetOptions{})
	if err != nil {
		return nil, nil, err
	}
	liveJob := job.DeletionTimestamp == nil && job.UID == owner.UID && job.Labels[ChildUIDLabel] == identity.ChildUID
	if !liveJob {
		return nil, nil, ErrUnverifiedExecutor
	}
	return pod, job, nil
}

// controllingJob is the owner reference of the Job that controls pod, or nil
// when no Job with one of these names does.
func controllingJob(pod *corev1.Pod, names ...string) *metav1.OwnerReference {
	owner := metav1.GetControllerOf(pod)
	isJob := owner != nil && owner.Kind == "Job" && owner.APIVersion == batchv1.SchemeGroupVersion.String()
	if !isJob || !slices.Contains(names, owner.Name) {
		return nil
	}
	return owner
}

// VerifyExecutor authenticates the projected Pod-bound token on the intended
// member API, then rechecks the Pod's owner, the approved executor digest and
// the Lease. The broker handler has already required a token and a complete identity.
func VerifyExecutor(ctx context.Context, member kubernetes.Interface, token, approvedImage string,
	identity ExecutorIdentity) error {
	review, err := member.AuthenticationV1().TokenReviews().Create(ctx, &authv1.TokenReview{
		Spec: authv1.TokenReviewSpec{Token: token, Audiences: []string{BrokerAudience}},
	}, metav1.CreateOptions{})
	if err != nil {
		return err
	}
	status := review.Status
	podNames := status.User.Extra["authentication.kubernetes.io/pod-name"]
	podUIDs := status.User.Extra["authentication.kubernetes.io/pod-uid"]
	authenticated := status.Authenticated && slices.Contains(status.Audiences, BrokerAudience)
	executorAccount := status.User.Username == "system:serviceaccount:"+apis.Namespace+":"+JobServiceAccount
	boundToPod := slices.Equal(podNames, authv1.ExtraValue{identity.PodName}) &&
		slices.Equal(podUIDs, authv1.ExtraValue{identity.PodUID})
	if !authenticated || !executorAccount || !boundToPod {
		return ErrUnverifiedExecutor
	}
	pod, _, err := readExecutor(ctx, member, identity, ImageOnlyExecutor(approvedImage, identity.ChildUID))
	if err != nil {
		return err
	}
	// A container can start before the kubelet publishes PodRunning. The
	// bound token and held lease still identify the executing Pod.
	if pod.Status.Phase != corev1.PodPending && pod.Status.Phase != corev1.PodRunning {
		return ErrUnverifiedExecutor
	}
	guard := Guard{
		leases: member.CoordinationV1().Leases(apis.Namespace),
		holder: UpgradeJobHolder + identity.ChildUID, executor: leaseExecutor(pod),
	}
	return guard.Check(ctx)
}
