package stationops

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/utils/ptr"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

var (
	clusterGVR    = schema.GroupVersionResource{Group: "rlinf.io", Version: "v1alpha1", Resource: "clusters"}
	enrollmentGVR = schema.GroupVersionResource{Group: "station.rlark.io", Version: "v1alpha1", Resource: "networkenrollments"}
)

type MemberClients interface {
	MemberClient(context.Context, string) (kubernetes.Interface, error)
}

// KubernetesTargets verifies the enrollment and the actual Kubernetes Node.
// The member client used here only needs to read Nodes.
type KubernetesTargets struct {
	Management dynamic.Interface
	Members    MemberClients
	Scope      coreclient.ConfigMapInterface
}

func fromUnstructured[T any](obj *unstructured.Unstructured) (T, error) {
	var out T
	err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &out)
	return out, err
}

func (k KubernetesTargets) Resolve(ctx context.Context, target Target) (string, error) {
	members, err := k.members(ctx)
	if err != nil {
		return "", err
	}
	index := slices.IndexFunc(members, func(m member) bool { return m.ID == target.ClusterID })
	if index < 0 {
		return "", ErrTarget
	}
	namespace := members[index].Namespace
	raw, err := k.Management.Resource(enrollmentGVR).Namespace(namespace).Get(ctx, target.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return "", ErrTarget
	}
	if err != nil {
		return "", fmt.Errorf("read station enrollment: %w", err)
	}
	enrollment, err := fromUnstructured[stationv1alpha1.NetworkEnrollment](raw)
	if err != nil || !enrolledAs(&enrollment, target) {
		return "", ErrTarget
	}
	member, err := k.Members.MemberClient(ctx, target.ClusterID)
	if errors.Is(err, stationidentity.ErrClusterNotRegistered) {
		return "", ErrTarget
	}
	if err != nil {
		return "", fmt.Errorf("open registered member: %w", err)
	}
	node, err := member.CoreV1().Nodes().Get(ctx, target.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return "", ErrTarget
	}
	if err != nil {
		return "", fmt.Errorf("read current member node: %w", err)
	}
	if string(node.UID) != target.NodeUID || !operableS1U(node) {
		return "", ErrTarget
	}
	return namespace, nil
}

// enrolledAs says whether the record is the live enrollment of exactly this Node.
func enrolledAs(enrollment *stationv1alpha1.NetworkEnrollment, target Target) bool {
	return !enrollment.Spec.Retired && enrollment.DeletionTimestamp == nil &&
		enrollment.Status.Phase == stationv1alpha1.NetworkEnrollmentEnrolled &&
		enrollment.Spec.ClusterID == target.ClusterID && enrollment.Spec.NodeUID == target.NodeUID
}

// members are the registered clusters in scope whose agent namespace is theirs alone, by ID.
func (k KubernetesTargets) members(ctx context.Context) ([]member, error) {
	scope, err := ReadMemberScope(ctx, k.Scope)
	if err != nil {
		return nil, err
	}
	clusters, err := k.Management.Resource(clusterGVR).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list station clusters: %w", err)
	}
	decoded := make([]rlarkv1alpha1.Cluster, 0, len(clusters.Items))
	owners := make(map[string]int, len(clusters.Items))
	for i := range clusters.Items {
		cluster, err := fromUnstructured[rlarkv1alpha1.Cluster](&clusters.Items[i])
		if err != nil {
			continue
		}
		decoded = append(decoded, cluster)
		owners[cluster.Spec.AgentNamespace]++
	}
	result := make([]member, 0, len(decoded))
	for _, cluster := range decoded {
		namespace := cluster.Spec.AgentNamespace
		if namespace == "" || owners[namespace] != 1 || cluster.Spec.Delisted || cluster.DeletionTimestamp != nil {
			continue
		}
		if scope.Allows(cluster.Name, string(cluster.UID)) {
			name := cmp.Or(cluster.Spec.DisplayName, cluster.Name)
			result = append(result, member{ID: cluster.Name, Name: name, Namespace: namespace})
		}
	}
	slices.SortFunc(result, func(a, b member) int { return strings.Compare(a.ID, b.ID) })
	return result, nil
}

type KubernetesJournal struct {
	// Commands must be a client scoped to a namespace dedicated to these
	// operations. Immutable records can be read by a separate executor.
	Commands coreclient.ConfigMapInterface
}

const commandDataKey = "command.json"
const issuedDataKey = "issued-at"

// deliveryWindow is how long after it was issued a command may still be sent to its robot.
const deliveryWindow = 45 * time.Second

func commandName(request Request) string {
	sum := sha256.Sum256([]byte(request.ClusterID + "\x00" + request.NodeUID + "\x00" + request.ID))
	return "station-command-" + hex.EncodeToString(sum[:])
}

func (j KubernetesJournal) Submit(ctx context.Context, command Command, at time.Time) (bool, error) {
	content, err := json.Marshal(command)
	if err != nil {
		return false, err
	}
	immutable := true
	entry := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:   commandName(command.Request),
			Labels: map[string]string{"station.rlark.io/robot-operation": "true"},
		},
		Immutable: &immutable,
		Data:      map[string]string{commandDataKey: string(content), issuedDataKey: at.Format(time.RFC3339Nano)},
	}
	_, err = j.Commands.Create(ctx, entry, metav1.CreateOptions{})
	if err == nil {
		return true, nil
	}
	if !apierrors.IsAlreadyExists(err) {
		return false, fmt.Errorf("create robot command: %w", err)
	}
	found, err := j.recorded(ctx, command)
	if err == nil && !found {
		return false, ErrConflict
	}
	return false, err
}

func (j KubernetesJournal) recorded(ctx context.Context, command Command) (bool, error) {
	existing, err := j.Commands.Get(ctx, commandName(command.Request), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read existing robot command: %w", err)
	}
	stored, issued, ok := readCommand(existing)
	if !ok || stored != command || existing.Labels["station.rlark.io/robot-operation"] != "true" {
		return false, ErrConflict
	}
	if time.Since(issued) > deliveryWindow {
		return false, errStale
	}
	return true, nil
}

// readCommand is the command a record holds and when it was issued; not ok when the record is not one Submit made.
func readCommand(record *corev1.ConfigMap) (command Command, issued time.Time, ok bool) {
	issued, err := time.Parse(time.RFC3339Nano, record.Data[issuedDataKey])
	if err != nil || !ptr.Deref(record.Immutable, false) {
		return command, issued, false
	}
	err = json.Unmarshal([]byte(record.Data[commandDataKey]), &command)
	return command, issued, err == nil
}
