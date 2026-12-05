package stationops

import (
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
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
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

func text(obj *unstructured.Unstructured, path ...string) string {
	value, _, _ := unstructured.NestedString(obj.Object, path...)
	return value
}

func (k KubernetesTargets) Resolve(ctx context.Context, target Target) (string, error) {
	if k.Management == nil || k.Members == nil {
		return "", errors.New("station target clients unavailable")
	}
	scope, err := ReadMemberScope(ctx, k.Scope)
	if err != nil {
		return "", err
	}
	clusters, err := k.Management.Resource(clusterGVR).List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", fmt.Errorf("list station clusters: %w", err)
	}
	if clusters.GetContinue() != "" {
		return "", errors.New("station cluster ownership list is incomplete")
	}
	index := slices.IndexFunc(clusters.Items, func(item unstructured.Unstructured) bool {
		return item.GetName() == target.ClusterID
	})
	if index < 0 {
		return "", ErrTarget
	}
	cluster := &clusters.Items[index]
	if !scope.Allows(cluster.GetName(), string(cluster.GetUID())) {
		return "", ErrTarget
	}
	namespace := text(cluster, "spec", "agentNamespace")
	delisted, _, err := unstructured.NestedBool(cluster.Object, "spec", "delisted")
	if err != nil || namespace == "" || delisted || cluster.GetDeletionTimestamp() != nil {
		return "", ErrTarget
	}
	for i := range clusters.Items {
		if i != index && text(&clusters.Items[i], "spec", "agentNamespace") == namespace {
			return "", ErrTarget
		}
	}
	enrollment, err := k.Management.Resource(enrollmentGVR).Namespace(namespace).Get(ctx, target.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return "", ErrTarget
	}
	if err != nil {
		return "", fmt.Errorf("read station enrollment: %w", err)
	}
	retired, _, err := unstructured.NestedBool(enrollment.Object, "spec", "retired")
	if err != nil || retired || enrollment.GetDeletionTimestamp() != nil ||
		text(enrollment, "status", "phase") != "Enrolled" ||
		text(enrollment, "spec", "clusterID") != target.ClusterID || text(enrollment, "spec", "nodeUID") != target.NodeUID {
		return "", ErrTarget
	}
	member, err := k.Members.MemberClient(ctx, target.ClusterID)
	if errors.Is(err, stationidentity.ErrClusterNotRegistered) {
		return "", ErrTarget
	}
	if err != nil {
		return "", fmt.Errorf("open registered member: %w", err)
	}
	if member == nil {
		return "", errors.New("member client unavailable")
	}
	node, err := member.CoreV1().Nodes().Get(ctx, target.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return "", ErrTarget
	}
	if err != nil {
		return "", fmt.Errorf("read current member node: %w", err)
	}
	if node.Name != target.Name || string(node.UID) != target.NodeUID || node.DeletionTimestamp != nil ||
		!strings.EqualFold(node.Labels["rlark.io/robot-model"], "s1u") ||
		node.Labels[stations.RobotHolderLabel] == stations.RobotHeldVendor {
		return "", ErrTarget
	}
	return namespace, nil
}

type KubernetesJournal struct {
	// Commands must be a client scoped to a namespace dedicated to these
	// operations. Immutable records can be read by a separate executor.
	Commands coreclient.ConfigMapInterface
}

const commandDataKey = "command.json"
const issuedDataKey = "issued-at"

func commandName(request Request) string {
	sum := sha256.Sum256([]byte(request.ClusterID + "\x00" + request.NodeUID + "\x00" + request.ID))
	return "station-command-" + hex.EncodeToString(sum[:])
}

func (j KubernetesJournal) Submit(ctx context.Context, command Command) (bool, error) {
	return j.submitAt(ctx, command, time.Now().UTC())
}

func (j KubernetesJournal) submitAt(ctx context.Context, command Command, at time.Time) (bool, error) {
	if j.Commands == nil {
		return false, errors.New("station command journal unavailable")
	}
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
	var stored Command
	if existing.Immutable == nil || !*existing.Immutable || existing.Labels["station.rlark.io/robot-operation"] != "true" ||
		json.Unmarshal([]byte(existing.Data[commandDataKey]), &stored) != nil || stored != command {
		return false, ErrConflict
	}
	return true, nil
}
