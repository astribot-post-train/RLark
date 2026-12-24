package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/util/retry"
)

const nodeJoinNodeUID = "rlark.io/ssh-join-node-uid"

// recordJoinedNodeUID records on the join the Node UID its installer wrote into output, once the member's API confirms it.
func (g *Service) recordJoinedNodeUID(ctx context.Context, j *rlarkv1alpha1.NodeJoin, output string) error {
	uid, err := reportedNodeUID(j, output)
	if err != nil || uid == "" {
		return err
	}
	client := g.kubeClient.RlinfV1alpha1().NodeJoins()
	err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current, err := client.Get(ctx, j.Name, metav1.GetOptions{})
		if err != nil {
			return err
		}
		if current.UID != j.UID {
			return fmt.Errorf("the SSH join was replaced")
		}
		if saved := current.Annotations[nodeJoinNodeUID]; saved != "" {
			if saved != uid {
				return fmt.Errorf("the native Node UID of this SSH join changed")
			}
			return nil
		}
		if err := g.verifyNativeJoinUID(ctx, current, uid); err != nil {
			return err
		}
		metav1.SetMetaDataAnnotation(&current.ObjectMeta, nodeJoinNodeUID, uid)
		_, err = client.Update(ctx, current, metav1.UpdateOptions{})
		return err
	})
	if err == nil {
		metav1.SetMetaDataAnnotation(&j.ObjectMeta, nodeJoinNodeUID, uid)
	}
	return err
}

// reportedNodeUID is the Node UID the installer of this very attempt wrote into output, if it has.
func reportedNodeUID(j *rlarkv1alpha1.NodeJoin, output string) (string, error) {
	uid, currentAttempt := "", false
	for _, raw := range strings.Split(output, "\n") {
		line := strings.TrimSpace(raw)
		if owner, ok := strings.CutPrefix(line, joinAttemptLogPrefix); ok {
			currentAttempt = owner == string(j.UID)
			continue
		}
		found, ok := strings.CutPrefix(line, joinNodeUIDLogPrefix+j.Spec.NodeName+" ")
		if !ok || !currentAttempt {
			continue
		}
		if len(validation.IsDNS1123Label(found)) != 0 || uid != "" && uid != found {
			return "", fmt.Errorf("conflicting or invalid native Node UID receipt")
		}
		uid = found
	}
	return uid, nil
}

// verifyNativeJoinUID asks the member's own API whether the join's Node has the UID, over answers that pass.
func (g *Service) verifyNativeJoinUID(ctx context.Context, j *rlarkv1alpha1.NodeJoin, uid string) error {
	var transient error
	err := wait.PollUntilContextTimeout(ctx, time.Second, 20*time.Second, true, func(call context.Context) (bool, error) {
		response, err := g.hooks.ProxyKubeRequest(call, http.MethodGet, provisionAgentID(j.Spec.ClusterID), "api/v1/nodes/"+j.Spec.NodeName, nil)
		if err != nil {
			var network net.Error
			if errors.As(err, &network) {
				transient = err
				return false, nil
			}
			return false, err
		}
		defer func() { _ = response.Body.Close() }()
		switch response.StatusCode {
		case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout, http.StatusInternalServerError:
			transient = fmt.Errorf("member API returned HTTP %d", response.StatusCode)
			return false, nil
		}
		var node corev1.Node
		if response.StatusCode != http.StatusOK || json.NewDecoder(response.Body).Decode(&node) != nil ||
			node.Name != j.Spec.NodeName || string(node.UID) != uid || node.DeletionTimestamp != nil {
			return false, fmt.Errorf("the member API did not confirm the SSH join's original Node UID")
		}
		return true, nil
	})
	if err != nil {
		return fmt.Errorf("verify the SSH join's Node UID: %w", errors.Join(err, transient))
	}
	return nil
}
