package stationops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"

	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
)

const (
	stationHoldReady    = "station.rlark.io/operator-hold"
	stationControlReady = "station.rlark.io/operator-power-pose"
	stationRestartReady = "station.rlark.io/operator-restart"
	stationLabelPrefix  = "station.rlark.io/operator-command-"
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
	if r.Nodes == nil || r.Name == "" {
		return nil, errors.New("operator member node client unavailable")
	}
	node, err := r.Nodes.Get(ctx, r.Name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	if node.Name != r.Name || node.UID == "" || node.DeletionTimestamp != nil ||
		!strings.EqualFold(node.Labels["rlark.io/robot-model"], "s1u") ||
		node.Labels[stations.RobotHolderLabel] == stations.RobotHeldVendor {
		return nil, ErrTarget
	}
	return node, nil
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

func (r MemberRobot) write(ctx context.Context, uid, kind, value, capability string) error {
	if r.IssuedAt.IsZero() || time.Since(r.IssuedAt) < -5*time.Second || time.Since(r.IssuedAt) > 45*time.Second {
		return errors.New("operator intent expired or does not have a valid issuance time")
	}
	node, err := r.read(ctx)
	if err != nil {
		return err
	}
	if string(node.UID) != uid {
		return ErrTarget
	}
	if node.Labels[capability] != uid {
		return errors.New("current device has not advertised the operator protocol")
	}
	label := stationLabelPrefix + kind
	if kind == "hold" && node.Labels[label] == value && node.Labels[label+"-uid"] == uid {
		return nil
	}
	if kind == "restart" {
		existing := node.Labels[label]
		if existing != "" && node.Labels[label+"-uid"] == uid {
			if existing == value {
				return nil
			}
			// The device reports either a completed boot or expiry before it claimed the request.
			if node.Labels["station.rlark.io/operator-restart-completed"] != existing &&
				node.Labels["station.rlark.io/operator-restart-expired"] != existing {
				return ErrConflict
			}
		}
	} else if existing := node.Labels[label]; existing != "" && existing != value {
		_, at, _ := strings.Cut(existing, ".")
		if kind == "hold" {
			_, requested, _ := strings.Cut(value, ".")
			oldRevision, _, _ := strings.Cut(at, ".")
			newRevision, _, _ := strings.Cut(requested, ".")
			old, oldErr := strconv.ParseInt(oldRevision, 10, 64)
			next, nextErr := strconv.ParseInt(newRevision, 10, 64)
			if nextErr != nil || oldErr == nil && next <= old {
				return ErrConflict
			}
		} else if ms, err := strconv.ParseInt(at, 10, 64); err == nil {
			if ms > r.IssuedAt.UnixMilli() || ms == r.IssuedAt.UnixMilli() && !strings.HasPrefix(value, "stop.") {
				return ErrConflict
			}
		}
	}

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
