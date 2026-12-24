package stationops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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
	if !operableS1U(node) {
		return nil, ErrTarget
	}
	return node, nil
}

// operableS1U is a live S1U robot RLark drives (not handed to the vendor).
func operableS1U(node *corev1.Node) bool {
	return node.DeletionTimestamp == nil && strings.EqualFold(node.Labels[stations.RobotModelLabel], "s1u") &&
		node.Labels[stations.RobotHolderLabel] != stations.RobotHeldVendor
}

// desiredPowers are the power states a robot can be asked to have.
var desiredPowers = []string{"off", "powered", "ready"}

// intent is one request to the device, written as labels on its Node.
type intent struct {
	kind  string
	value string
	// capability is the label by which the device says it takes this kind of intent.
	capability string
}

// commandIntent is what a journalled command, issued at that time, writes on its robot's Node.
func commandIntent(command Command, issued time.Time) (intent, error) {
	timed := timedValue(command.Value, issued)
	switch command.Kind {
	case "power":
		if slices.Contains(desiredPowers, command.Value) {
			return intent{"power", timed, stationControlReady}, nil
		}
	case "pose":
		if command.Value == "stop" {
			return intent{"pose", timed, stationControlReady}, nil
		}
	case "machine-restart":
		if command.Value == "" {
			return intent{"restart", restartToken(command.NodeUID, command.ID), stationRestartReady}, nil
		}
	}
	return intent{}, errors.New("unsupported station command")
}

// timedValue is a power or pose intent as it is written on the Node, and as the device repeats it once it is applied.
func timedValue(value string, issued time.Time) string {
	return value + "." + strconv.FormatInt(issued.UnixMilli(), 10)
}

func restartToken(uid, requestID string) string {
	digest := sha256.Sum256([]byte(uid + "\x00" + requestID))
	return "operator-" + hex.EncodeToString(digest[:10])
}

// restartReported says whether the device reported the end of the restart: booted again, or expired unclaimed.
func restartReported(labels map[string]string, token string) bool {
	return labels[restartCompletedLabel] == token || labels[restartExpiredLabel] == token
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
	node, err := r.read(ctx)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNotSent, err)
	}
	if string(node.UID) != uid {
		return ErrTarget
	}
	if node.Labels[next.capability] != uid {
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

// checkOrder says whether the intent is on the Node already, or refuses it as older than (or racing) the one written there.
func checkOrder(labels map[string]string, uid string, next intent) (unchanged bool, err error) {
	label := stationLabelPrefix + next.kind
	existing, ours := labels[label], labels[label+"-uid"] == uid
	if existing == "" {
		return false, nil
	}
	if existing == next.value {
		// A repeated restart or hold is not written again; a power or pose intent is.
		return ours && (next.kind == "restart" || next.kind == "hold"), nil
	}
	var follows bool
	switch next.kind {
	case "restart":
		follows = !ours || restartReported(labels, existing)
	case "hold":
		follows = intentOrder(next.value) > intentOrder(existing)
	default:
		follows = issuedAfter(next.value, existing)
	}
	if !follows {
		return false, ErrConflict
	}
	return false, nil
}

// issuedAfter orders the power or pose intents (value.time) of a Node: a stop wins over another of the same millisecond.
func issuedAfter(next, existing string) bool {
	written, issued := intentOrder(existing), intentOrder(next)
	if issued == written {
		return strings.HasPrefix(next, "stop.")
	}
	return issued > written
}

// intentOrder is the part of a value that orders it, its second: the time of a power or pose intent
// (value.time), the revision of a hold (id.revision.deadline). A value without one is older than any other.
func intentOrder(value string) int64 {
	_, rest, _ := strings.Cut(value, ".")
	order, _, _ := strings.Cut(rest, ".")
	number, err := strconv.ParseInt(order, 10, 64)
	if err != nil {
		return 0
	}
	return number
}
