package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
)

const nodeJoinNodeUID = "rlark.io/ssh-join-node-uid"

// recordJoinedNodeUID records on the join the Node UID its installer wrote into output, once the member's API confirms it.
func (g *Service) recordJoinedNodeUID(ctx context.Context, j *rlarkv1alpha1.NodeJoin, output string) error {
	uid := reportedNodeUID(j, output)
	if uid == "" {
		return nil
	}
	client := g.kubeClient.RlinfV1alpha1().NodeJoins()
	err := changeObject(ctx, j.Name, client.Get, client.Update, func(current *rlarkv1alpha1.NodeJoin) error {
		if current.UID != j.UID {
			return fmt.Errorf("the SSH join was replaced")
		}
		if err := setReceipt(&current.ObjectMeta, nodeJoinNodeUID, uid, "the native Node UID of this SSH join changed"); err != nil {
			return err
		}
		return g.verifyNativeJoinUID(ctx, current, uid)
	})
	if err == nil {
		metav1.SetMetaDataAnnotation(&j.ObjectMeta, nodeJoinNodeUID, uid)
	}
	return err
}

// reportedNodeUID is the last Node UID the installer of this very attempt wrote into output, if it has.
func reportedNodeUID(j *rlarkv1alpha1.NodeJoin, output string) string {
	uid, currentAttempt := "", false
	for line := range strings.Lines(output) {
		line = strings.TrimSpace(line)
		if owner, ok := strings.CutPrefix(line, joinAttemptLogPrefix); ok {
			currentAttempt = owner == string(j.UID)
		}
		if found, ok := strings.CutPrefix(line, joinNodeUIDLogPrefix+j.Spec.NodeName+" "); ok && currentAttempt {
			uid = found
		}
	}
	return uid
}

// memberBusy are the answers of a member's API, or of the way to it, that pass.
var memberBusy = []int{
	http.StatusTooManyRequests, http.StatusInternalServerError,
	http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout,
}

// verifyNativeJoinUID asks the member's own API whether the join's Node has the UID, over answers that pass.
func (g *Service) verifyNativeJoinUID(ctx context.Context, j *rlarkv1alpha1.NodeJoin, uid string) error {
	var transient error
	err := wait.PollUntilContextTimeout(ctx, time.Second, 20*time.Second, true, func(call context.Context) (bool, error) {
		status, body, err := g.memberRead(call, j.Spec.ClusterID, "api/v1/nodes/"+j.Spec.NodeName)
		var network net.Error
		switch {
		case slices.Contains(memberBusy, status):
			transient = fmt.Errorf("member API returned HTTP %d", status)
			return false, nil
		case errors.As(err, &network):
			transient = err
			return false, nil
		case err != nil:
			return false, err
		}
		var node corev1.Node
		answered := status == http.StatusOK && json.Unmarshal(body, &node) == nil
		original := node.Name == j.Spec.NodeName && string(node.UID) == uid && node.DeletionTimestamp == nil
		if !answered || !original {
			return false, fmt.Errorf("the member API did not confirm the SSH join's original Node UID")
		}
		return true, nil
	})
	if err != nil {
		return fmt.Errorf("verify the SSH join's Node UID: %w", errors.Join(err, transient))
	}
	return nil
}
