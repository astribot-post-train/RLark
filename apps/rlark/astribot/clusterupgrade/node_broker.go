package clusterupgrade

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeagent"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// NodeImageGrantAnnotation is reserved for the management plane. It stores a
// grant and its direction on the same object as the image it authorizes, so
// the image and the spent grant share a single resourceVersion.
const NodeImageGrantAnnotation = "rlark.io/node-image-upgrade-grant"

type NodeImageGrant struct {
	ClusterUID, DaemonSetUID, ChildUID types.UID
	Before, Target, ExecutorImage      string
	Deployment                         Images
	Expires                            time.Time
	Phase                              NodeImagePhase
}

type NodeImagePhase string

const (
	NodeImageApproved   NodeImagePhase = "Approved"
	NodeImageApplied    NodeImagePhase = "Applied"
	NodeImageRolledBack NodeImagePhase = "RolledBack"
)

type NodeImageAction string

const (
	ReadNodeImage      NodeImageAction = "read"
	ApplyNodeImage     NodeImageAction = "apply"
	RestoreNodeImage   NodeImageAction = "rollback"
	ObserveNodeRollout NodeImageAction = "observe"
)

var ErrNodeImageGrant = errors.New("no matching active node Agent image grant")

// NodeImageBroker is the management-side authority for node Agent image changes.
// Member must return a verifier client for exactly the requested membership.
// It is never returned to, or constructed from credentials provided by, the Job.
type NodeImageBroker struct {
	Management client.Client
	Issuer     *BatchGrantIssuer
	Member     func(context.Context, string, types.UID) (kubernetes.Interface, error)
}

type NodeImageResult struct {
	ClusterUID types.UID      `json:"clusterUID"`
	Before     string         `json:"before"`
	Target     string         `json:"target"`
	Phase      NodeImagePhase `json:"phase"`
	Deployment Images         `json:"deployment"`
	Ready      bool           `json:"ready"`
}

// Execute re-reads and authorizes every operation. The worker supplies identity
// and direction only. The approved images never come from a worker request.
// A grant write that loses the Cluster resourceVersion race re-reads and re-authorizes.
func (b NodeImageBroker) Execute(ctx context.Context, cluster string, identity ExecutorIdentity, token string, action NodeImageAction) (NodeImageResult, error) {
	var result NodeImageResult
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var err error
		result, err = b.execute(ctx, cluster, identity, token, action)
		return err
	})
	return result, err
}

func (b NodeImageBroker) execute(ctx context.Context, name string, identity ExecutorIdentity, token string, action NodeImageAction) (NodeImageResult, error) {
	cluster := &rlark.Cluster{}
	if err := b.Management.Get(ctx, client.ObjectKey{Name: name}, cluster); err != nil {
		return NodeImageResult{}, err
	}
	grant, grantErr := currentNodeImageGrant(cluster, identity)
	issue := action == ReadNodeImage && b.Issuer != nil && errors.Is(grantErr, ErrNodeImageGrant) && mayIssueGrant(cluster, identity, time.Now())
	if grantErr != nil && !issue {
		return NodeImageResult{}, grantErr
	}
	member, err := b.Member(ctx, name, cluster.UID)
	if err != nil {
		return NodeImageResult{}, err
	}
	if issue {
		grant, err = b.Issuer.approve(ctx, cluster, member, identity, token)
		if err != nil {
			return NodeImageResult{}, err
		}
		if err := b.storeGrant(ctx, cluster, grant, grant.Before); err != nil {
			return NodeImageResult{}, err
		}
	} else if err := VerifyExecutor(ctx, member, token, grant.ExecutorImage, identity); err != nil {
		return NodeImageResult{}, err
	}
	daemonSet, err := member.AppsV1().DaemonSets(Namespace).Get(ctx, nodeagent.Name, metav1.GetOptions{})
	if err != nil {
		return NodeImageResult{}, err
	}
	if !ownsNodeDaemonSet(daemonSet, grant) {
		return NodeImageResult{}, nodeagent.ErrImageDeclarationChanged
	}
	result := NodeImageResult{ClusterUID: grant.ClusterUID, Before: grant.Before, Target: grant.Target, Phase: grant.Phase, Deployment: grant.Deployment}
	switch action {
	case ReadNodeImage:
		return result, nil
	case ObserveNodeRollout:
		result.Ready, err = observeAvailableNodeAgents(ctx, member, daemonSet, grant)
		return result, err
	case ApplyNodeImage, RestoreNodeImage:
		return result, b.change(ctx, cluster, grant, action)
	default:
		return NodeImageResult{}, ErrNodeImageGrant
	}
}

func currentNodeImageGrant(cluster *rlark.Cluster, identity ExecutorIdentity) (NodeImageGrant, error) {
	grant, err := readNodeImageGrant(cluster, types.UID(identity.ChildUID))
	if err != nil {
		return NodeImageGrant{}, err
	}
	if !time.Now().Before(grant.Expires) {
		return NodeImageGrant{}, ErrNodeImageGrant
	}
	return grant, nil
}

func readNodeImageGrant(cluster *rlark.Cluster, childUID types.UID) (NodeImageGrant, error) {
	var grant NodeImageGrant
	imageOnly := cluster.DeletionTimestamp == nil && cluster.Annotations[DriverAnnotation] == DriverImageOnly
	parsed := json.Unmarshal([]byte(cluster.Annotations[NodeImageGrantAnnotation]), &grant) == nil
	forChild := grant.ClusterUID == cluster.UID && childUID != "" && grant.ChildUID == childUID
	complete := grant.DaemonSetUID != "" && grant.Before != "" && !grant.Expires.IsZero()
	if !imageOnly || !parsed || !forChild || !complete {
		return NodeImageGrant{}, ErrNodeImageGrant
	}
	for _, image := range []string{grant.Before, grant.Target, grant.ExecutorImage, grant.Deployment.Agent, grant.Deployment.Tools} {
		if _, err := pinnedImage(image); err != nil {
			return NodeImageGrant{}, ErrNodeImageGrant
		}
	}
	expected, ok := declaredImage(grant)
	if !ok {
		return NodeImageGrant{}, ErrNodeImageGrant
	}
	if nodes := cluster.Spec.NodeAgents; nodes == nil || !nodes.Enabled || nodes.Image != expected {
		return NodeImageGrant{}, nodeagent.ErrImageDeclarationChanged
	}
	return grant, nil
}

// declaredImage is the node Agent image that a grant in this phase declares.
func declaredImage(grant NodeImageGrant) (string, bool) {
	switch grant.Phase {
	case NodeImageApproved, NodeImageRolledBack:
		return grant.Before, true
	case NodeImageApplied:
		return grant.Target, true
	}
	return "", false
}

func (b NodeImageBroker) change(ctx context.Context, cluster *rlark.Cluster, grant NodeImageGrant, action NodeImageAction) error {
	var image string
	if action == ApplyNodeImage {
		if grant.Phase == NodeImageRolledBack {
			return ErrNodeImageGrant
		}
		if grant.Phase == NodeImageApplied {
			return nil
		}
		grant.Phase, image = NodeImageApplied, grant.Target
	} else {
		if grant.Phase == NodeImageRolledBack {
			return nil
		}
		grant.Phase, image = NodeImageRolledBack, grant.Before
	}
	return b.storeGrant(ctx, cluster, grant, image)
}

func (b NodeImageBroker) storeGrant(ctx context.Context, cluster *rlark.Cluster, grant NodeImageGrant, image string) error {
	payload, _ := json.Marshal(grant)
	receipt, _ := json.Marshal(grantReceipt{ClusterUID: grant.ClusterUID, ChildUID: grant.ChildUID, Expires: grant.Expires})
	updated := cluster.DeepCopy()
	updated.Spec.NodeAgents.Image = image
	updated.Annotations[NodeImageGrantAnnotation] = string(payload)
	updated.Annotations[nodeImageGrantReceipt] = string(receipt)
	// A late apply cannot race a rollback. Their grant and image updates use
	// the same Cluster resourceVersion, even if the rollback is a no-op.
	return b.Management.Update(ctx, updated)
}

func ownsNodeDaemonSet(ds *appsv1.DaemonSet, grant NodeImageGrant) bool {
	return ds.UID == grant.DaemonSetUID && ds.DeletionTimestamp == nil && ds.Labels[nodeagent.ManagedByLabel] == nodeagent.ManagedBy
}

// observeNodeImage reports a completed rollout of a spent grant's image.
func observeNodeImage(ds *appsv1.DaemonSet, grant NodeImageGrant) bool {
	image, ok := declaredImage(grant)
	status := ds.Status
	return ok && grant.Phase != NodeImageApproved && hasNodeAgentImage(ds.Spec.Template.Spec.Containers, image) &&
		status.ObservedGeneration >= ds.Generation && status.DesiredNumberScheduled > 0 &&
		status.UpdatedNumberScheduled == status.DesiredNumberScheduled &&
		status.NumberAvailable == status.DesiredNumberScheduled && status.NumberMisscheduled == 0
}

func hasNodeAgentImage(containers []corev1.Container, image string) bool {
	return slices.ContainsFunc(containers, func(c corev1.Container) bool { return c.Name == nodeagent.Name && c.Image == image })
}

// An unavailable node can only be deferred when a current owned Pod proves
// this DaemonSet actually targets it. An online node must run the intended
// image and be Ready; a missing Pod cannot be counted as offline.
func observeAvailableNodeAgents(ctx context.Context, member kubernetes.Interface, ds *appsv1.DaemonSet, grant NodeImageGrant) (bool, error) {
	if observeNodeImage(ds, grant) {
		return true, nil
	}
	image, ok := declaredImage(grant)
	status := ds.Status
	spent := ok && grant.Phase != NodeImageApproved
	rolledOut := ds.Spec.Selector != nil && status.ObservedGeneration >= ds.Generation &&
		status.DesiredNumberScheduled != 0 && status.NumberMisscheduled == 0
	if !spent || !rolledOut || !hasNodeAgentImage(ds.Spec.Template.Spec.Containers, image) {
		return false, nil
	}
	selector, err := metav1.LabelSelectorAsSelector(ds.Spec.Selector)
	if err != nil {
		return false, err
	}
	pods, err := member.CoreV1().Pods(ds.Namespace).List(ctx, metav1.ListOptions{LabelSelector: selector.String()})
	if err != nil {
		return false, err
	}
	nodes, err := member.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return false, err
	}
	nodesByName := make(map[string]*corev1.Node, len(nodes.Items))
	for i := range nodes.Items {
		nodesByName[nodes.Items[i].Name] = &nodes.Items[i]
	}
	var available int32
	covered := make(map[string]bool)
	for _, pod := range pods.Items {
		if !activeDaemonSetPod(&pod, ds) {
			continue
		}
		if covered[pod.Spec.NodeName] {
			return false, nil
		}
		covered[pod.Spec.NodeName] = true
		switch nodeReady(nodesByName[pod.Spec.NodeName]) {
		case corev1.ConditionFalse, corev1.ConditionUnknown:
			continue
		case corev1.ConditionTrue:
		default:
			return false, nil
		}
		podReady := slices.ContainsFunc(pod.Status.Conditions, func(c corev1.PodCondition) bool {
			return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue
		})
		if !podReady || !hasNodeAgentImage(pod.Spec.Containers, image) {
			return false, nil
		}
		available++
	}
	return available > 0 && len(covered) == int(status.DesiredNumberScheduled), nil
}

// activeDaemonSetPod is a scheduled, non-terminal Pod controlled by exactly this DaemonSet.
func activeDaemonSetPod(pod *corev1.Pod, ds *appsv1.DaemonSet) bool {
	owner := metav1.GetControllerOf(pod)
	return pod.Spec.NodeName != "" && owner != nil && owner.UID == ds.UID && owner.Name == ds.Name &&
		owner.Kind == "DaemonSet" && owner.APIVersion == appsv1.SchemeGroupVersion.String() &&
		pod.DeletionTimestamp == nil && pod.Status.Phase != corev1.PodFailed && pod.Status.Phase != corev1.PodSucceeded
}

// nodeReady is the Ready status of a live Node, or "" for a missing or deleting one.
func nodeReady(node *corev1.Node) corev1.ConditionStatus {
	if node == nil || node.DeletionTimestamp != nil {
		return ""
	}
	for _, condition := range node.Status.Conditions {
		if condition.Type == corev1.NodeReady {
			return condition.Status
		}
	}
	return ""
}

// VerifyManagedNodeCompletion checks persisted management and member evidence
// after the executor is gone. Grant expiry disables writes, but does not
// invalidate evidence for the same applied attempt.
func VerifyManagedNodeCompletion(cluster *rlark.Cluster, ds *appsv1.DaemonSet, job *rlark.ClusterUpgradeJob, checkpoint Checkpoint) bool {
	images, node, err := parseImagePlan(job.Spec.ConfigPatch, true)
	completed := checkpoint.Completed && !checkpoint.RollingBack
	if err != nil || !completed || images != checkpoint.Target || node != checkpoint.NodeImage {
		return false
	}
	grant, err := readNodeImageGrant(cluster, job.UID)
	if err != nil {
		return false
	}
	sameNodeAgent := grant.ClusterUID == types.UID(checkpoint.NodeAgent.ClusterUID) && grant.Before == checkpoint.NodeAgent.Before && grant.Target == node
	sameAttempt := grant.Phase == NodeImageApplied && grant.Deployment == images && grant.ExecutorImage == job.Spec.Image
	if !sameNodeAgent || !sameAttempt {
		return false
	}
	return ownsNodeDaemonSet(ds, grant) && observeNodeImage(ds, grant)
}
