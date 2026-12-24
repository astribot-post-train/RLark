package stationidentity

import (
	"context"
	"errors"
	"fmt"
	"slices"

	authv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

var (
	ErrClusterNotRegistered = errors.New("cluster is not registered")
	ErrIdentityUnavailable  = errors.New("identity verification unavailable")
	ErrIdentityDenied       = errors.New("identity denied")
)

// IdentityReader resolves fresh, server-side evidence from a registered cluster.
type IdentityReader interface {
	Authenticate(context.Context, string) (Evidence, error)
	// CurrentNodeUID is the UID of the Node of the name now: a historical heartbeat is not proof that it still exists.
	CurrentNodeUID(context.Context, string) (string, error)
}

// Evidence is what a verified Pod-bound token says of its caller: the Node its Pod runs on.
type Evidence struct {
	ClusterID, NodeName, NodeUID string
	// SystemUUID is the Node's (status.nodeInfo.systemUUID, the kubelet's
	// reading of the machine's firmware): it tells a reinstalled machine from
	// another one, and is evidence only.
	SystemUUID string
	// NodeLabels and NodeInfo are read server-side after token verification;
	// callers cannot submit them as identity evidence.
	NodeLabels map[string]string
	NodeInfo   corev1.NodeSystemInfo
	// NodePressures are the pressure conditions that are True on that Node.
	NodePressures []string
}

// Registration is supplied by a trusted server-side registry, never by the
// caller. The client must target that registered cluster with verified TLS.
type Registration struct {
	ClusterID, Namespace, ServiceAccount, ServiceAccountUID, Audience string
}

type registeredReader struct {
	registration Registration
	client       kubernetes.Interface
}

func (r registeredReader) CurrentNodeUID(ctx context.Context, nodeName string) (string, error) {
	node, err := r.client.CoreV1().Nodes().Get(ctx, nodeName, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("read current member Node: %w", err)
	}
	if node.DeletionTimestamp != nil {
		return "", ErrIdentityDenied
	}
	return string(node.UID), nil
}

// Authenticate resolves a Pod-bound token with the registered cluster's API to
// the Node the Pod runs on.
func (r registeredReader) Authenticate(ctx context.Context, token string) (Evidence, error) {
	client, reg := r.client, r.registration
	review, err := client.AuthenticationV1().TokenReviews().Create(ctx, &authv1.TokenReview{
		Spec: authv1.TokenReviewSpec{Token: token, Audiences: []string{reg.Audience}},
	}, metav1.CreateOptions{})
	if err != nil {
		return Evidence{}, fmt.Errorf("%w: TokenReview request failed: %w", ErrIdentityUnavailable, err)
	}
	user, authenticated := review.Status.User, review.Status.Authenticated && review.Status.Error == ""
	ofAgent := user.Username == "system:serviceaccount:"+reg.Namespace+":"+reg.ServiceAccount && user.UID == reg.ServiceAccountUID
	if !authenticated || !ofAgent {
		return Evidence{}, errors.New("token review rejected identity")
	}
	names, uids := user.Extra["authentication.kubernetes.io/pod-name"], user.Extra["authentication.kubernetes.io/pod-uid"]
	if len(names) != 1 || len(uids) != 1 {
		return Evidence{}, errors.New("token missing bound pod identity")
	}
	pod, err := client.CoreV1().Pods(reg.Namespace).Get(ctx, names[0], metav1.GetOptions{})
	if err != nil {
		return Evidence{}, readError("bound Pod", err)
	}
	if pod.Spec.NodeName == "" {
		return Evidence{}, errors.New("pod has no assigned node")
	}
	sa, err := client.CoreV1().ServiceAccounts(reg.Namespace).Get(ctx, reg.ServiceAccount, metav1.GetOptions{})
	if err != nil {
		return Evidence{}, readError("registered ServiceAccount", err)
	}
	node, err := client.CoreV1().Nodes().Get(ctx, pod.Spec.NodeName, metav1.GetOptions{})
	if err != nil {
		return Evidence{}, readError("bound Node", err)
	}
	ofPod := string(pod.UID) == uids[0] && pod.Spec.ServiceAccountName == reg.ServiceAccount
	registered := string(sa.UID) == reg.ServiceAccountUID && slices.Contains(review.Status.Audiences, reg.Audience)
	current := pod.DeletionTimestamp == nil && sa.DeletionTimestamp == nil && node.DeletionTimestamp == nil
	if !ofPod || !registered || !current {
		return Evidence{}, errors.New("the token is not of a current Pod of the registered ServiceAccount on a current Node")
	}
	// The Node is in hand for its UID; its system UUID and pressure are stored
	// with the report it vouches for, so no agent is given a way to read or to state them.
	return Evidence{
		ClusterID: reg.ClusterID, NodeName: node.Name, NodeUID: string(node.UID), SystemUUID: node.Status.NodeInfo.SystemUUID,
		NodeLabels: node.Labels, NodeInfo: node.Status.NodeInfo, NodePressures: pressuresOf(node),
	}, nil
}

// pressuresOf are the pressure conditions that are True on the Node.
func pressuresOf(node *corev1.Node) []string {
	kinds := []corev1.NodeConditionType{corev1.NodeDiskPressure, corev1.NodeMemoryPressure, corev1.NodePIDPressure}
	pressures := []string{}
	for _, condition := range node.Status.Conditions {
		if condition.Status == corev1.ConditionTrue && slices.Contains(kinds, condition.Type) {
			pressures = append(pressures, string(condition.Type))
		}
	}
	return pressures
}

// readError is a failed read of what vouches for a token: a missing object denies the token, any other failure
// leaves it unverified.
func readError(what string, err error) error {
	if apierrors.IsNotFound(err) {
		return fmt.Errorf("read %s: %w", what, err)
	}
	return fmt.Errorf("%w: read %s: %w", ErrIdentityUnavailable, what, err)
}
