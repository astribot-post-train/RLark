package stationops

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/util/retry"

	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

const (
	stationHoldReady    = "station.rlark.io/operator-hold"
	stationControlReady = "station.rlark.io/operator-power-pose"
	stationRestartReady = "station.rlark.io/operator-restart"
	stationLabelPrefix  = "station.rlark.io/operator-command-"

	// The device reports a restart token here once it booted again or the request expired unclaimed.
	restartCompletedLabel = "station.rlark.io/operator-restart-completed"
	restartExpiredLabel   = "station.rlark.io/operator-restart-expired"
)

// MemberRobot writes only Astribot device intents on the bound member Node.
// A field-scoped admission policy must constrain its service account to the
// intent labels. The device uses the existing power, pose and reboot guards.
type MemberRobot struct {
	Nodes    coreclient.NodeInterface
	Name     string
	IssuedAt time.Time
}

// read is the robot's Node, which must still be the instance uid and operable.
func (r MemberRobot) read(ctx context.Context, uid string) (*corev1.Node, error) {
	node, err := r.Nodes.Get(ctx, r.Name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	if string(node.UID) != uid || !operableS1U(node) {
		return nil, ErrTarget
	}
	return node, nil
}

// operableS1U is a live S1U robot RLark drives (not handed to the vendor).
func operableS1U(node *corev1.Node) bool {
	return node.DeletionTimestamp == nil && strings.EqualFold(node.Labels[stationv1alpha1.RobotModelLabel], "s1u") &&
		node.Labels[stations.RobotHolderLabel] != stations.RobotHeldVendor
}

type patchOperation struct {
	Operation string `json:"op"`
	Path      string `json:"path"`
	Value     any    `json:"value"`
}

// write puts one intent on the Node. Another writer of the Node (kubelet, the device's labels) between the read and
// the patch fails the patch's resourceVersion test: the Node is read and the order checked again.
func (r MemberRobot) write(ctx context.Context, uid string, next intent) error {
	if time.Since(r.IssuedAt) < -5*time.Second || time.Since(r.IssuedAt) > deliveryWindow {
		return fmt.Errorf("operator intent expired or does not have a valid issuance time: %w", ErrNotSent)
	}
	err := retry.OnError(retry.DefaultRetry, patchRefused, func() error {
		return r.writeOnce(ctx, uid, next)
	})
	if patchRefused(err) {
		return fmt.Errorf("%w: %w", ErrNotSent, err)
	}
	return err
}

// patchRefused is an answer by which the API server applied nothing: a failed test of the JSON patch and a denial of
// the admission policy are both 422.
func patchRefused(err error) bool {
	return apierrors.IsInvalid(err) || apierrors.IsConflict(err) || apierrors.IsForbidden(err)
}

func (r MemberRobot) writeOnce(ctx context.Context, uid string, next intent) error {
	node, err := r.read(ctx, uid)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNotSent, err)
	}
	if node.Labels[intentRules[next.kind].capability] != uid {
		return fmt.Errorf("current device has not advertised the operator protocol: %w", ErrNotSent)
	}
	if unchanged, err := checkOrder(node.Labels, uid, next); unchanged || err != nil {
		return err
	}
	label := stationLabelPrefix + next.kind
	labelPointer := func(key string) string {
		return "/metadata/labels/" + strings.ReplaceAll(key, "/", "~1")
	}
	operations := []patchOperation{
		{"test", "/metadata/uid", uid},
		{"test", "/metadata/resourceVersion", node.ResourceVersion},
		{"add", labelPointer(label + "-uid"), uid},
		{"add", labelPointer(label), next.value},
	}
	if next.kind == "restart" {
		operations = append(operations, patchOperation{
			"add", labelPointer(label + "-expires"), strconv.FormatInt(r.IssuedAt.Add(2*time.Minute).Unix(), 10),
		})
	}
	patch, err := json.Marshal(operations)
	if err != nil {
		return err
	}
	_, err = r.Nodes.Patch(ctx, r.Name, types.JSONPatchType, patch, metav1.PatchOptions{})
	return err
}
