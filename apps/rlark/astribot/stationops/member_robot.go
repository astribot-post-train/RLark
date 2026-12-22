package stationops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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

func (r MemberRobot) read(ctx context.Context) (*corev1.Node, error) {
	node, err := r.Nodes.Get(ctx, r.Name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	if node.Name != r.Name || node.UID == "" || !operableS1U(node) {
		return nil, ErrTarget
	}
	return node, nil
}

// operableS1U is a live S1U robot RLark drives (not handed to the vendor).
func operableS1U(node *corev1.Node) bool {
	return node.DeletionTimestamp == nil && strings.EqualFold(node.Labels["rlark.io/robot-model"], "s1u") &&
		node.Labels[stations.RobotHolderLabel] != stations.RobotHeldVendor
}

func (r MemberRobot) CurrentUID(ctx context.Context) (string, error) {
	node, err := r.read(ctx)
	if err != nil {
		return "", err
	}
	return string(node.UID), nil
}

func (r MemberRobot) Power(ctx context.Context, uid, value string) error {
	return r.write(ctx, uid, "power", value+"."+strconv.FormatInt(r.IssuedAt.UnixMilli(), 10), stationControlReady)
}

func (r MemberRobot) Pose(ctx context.Context, uid, action string) error {
	return r.write(ctx, uid, "pose", action+"."+strconv.FormatInt(r.IssuedAt.UnixMilli(), 10), stationControlReady)
}

func (r MemberRobot) Restart(ctx context.Context, uid, requestID string) error {
	return r.write(ctx, uid, "restart", restartToken(uid, requestID), stationRestartReady)
}

func restartToken(uid, requestID string) string {
	digest := sha256.Sum256([]byte(uid + "\x00" + requestID))
	return "operator-" + hex.EncodeToString(digest[:10])
}

type patchOperation struct {
	Operation string `json:"op"`
	Path      string `json:"path"`
	Value     any    `json:"value"`
}

// write puts one intent on the Node. Another writer of the Node (kubelet, the device's labels) between the read and
// the patch fails the patch's resourceVersion test: the Node is read and the order checked again.
func (r MemberRobot) write(ctx context.Context, uid, kind, value, capability string) error {
	if r.IssuedAt.IsZero() || time.Since(r.IssuedAt) < -5*time.Second || time.Since(r.IssuedAt) > deliveryWindow {
		return fmt.Errorf("operator intent expired or does not have a valid issuance time: %w", ErrNotSent)
	}
	err := retry.OnError(retry.DefaultRetry, patchRefused, func() error {
		return r.writeOnce(ctx, uid, kind, value, capability)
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

func (r MemberRobot) writeOnce(ctx context.Context, uid, kind, value, capability string) error {
	node, err := r.read(ctx)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNotSent, err)
	}
	if string(node.UID) != uid {
		return ErrTarget
	}
	if node.Labels[capability] != uid {
		return fmt.Errorf("current device has not advertised the operator protocol: %w", ErrNotSent)
	}
	if unchanged, err := r.checkOrder(node.Labels, kind, uid, value); unchanged || err != nil {
		return err
	}
	label := stationLabelPrefix + kind
	labelPointer := func(key string) string {
		return "/metadata/labels/" + strings.ReplaceAll(key, "/", "~1")
	}
	operations := []patchOperation{
		{"test", "/metadata/uid", uid},
		{"test", "/metadata/resourceVersion", node.ResourceVersion},
		{"add", labelPointer(label + "-uid"), uid},
		{"add", labelPointer(label), value},
	}
	if kind == "restart" {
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

// checkOrder says whether value is on the Node already, or refuses it as older than (or racing) the intent written there.
func (r MemberRobot) checkOrder(labels map[string]string, kind, uid, value string) (unchanged bool, err error) {
	label := stationLabelPrefix + kind
	existing, ours := labels[label], labels[label+"-uid"] == uid
	sameIntent := existing == value && ours
	if kind == "restart" {
		if sameIntent {
			return true, nil
		}
		if existing == "" || !ours {
			return false, nil
		}
		if labels[restartCompletedLabel] != existing && labels[restartExpiredLabel] != existing {
			return false, ErrConflict
		}
		return false, nil
	}
	if existing == "" || existing == value {
		return kind == "hold" && sameIntent, nil
	}
	_, at, _ := strings.Cut(existing, ".")
	if kind == "hold" {
		_, requested, _ := strings.Cut(value, ".")
		oldRevision, _, _ := strings.Cut(at, ".")
		newRevision, _, _ := strings.Cut(requested, ".")
		old, oldErr := strconv.ParseInt(oldRevision, 10, 64)
		next, nextErr := strconv.ParseInt(newRevision, 10, 64)
		if nextErr != nil || oldErr == nil && next <= old {
			return false, ErrConflict
		}
		return false, nil
	}
	ms, err := strconv.ParseInt(at, 10, 64)
	issued := r.IssuedAt.UnixMilli()
	if err == nil && (ms > issued || ms == issued && !strings.HasPrefix(value, "stop.")) {
		return false, ErrConflict
	}
	return false, nil
}
