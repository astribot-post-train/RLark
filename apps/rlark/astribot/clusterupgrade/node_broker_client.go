package clusterupgrade

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
)

const BrokerTokenMount = "/var/run/rlark-upgrade/broker"

func readBrokerToken() (string, error) {
	data, err := os.ReadFile(BrokerTokenMount + "/token")
	return strings.TrimSpace(string(data)), err
}

// brokerConnection reaches the broker a member policy trusts.
type brokerConnection struct {
	endpoint string
	client   *http.Client
}

func newBrokerConnection(origin, caPEM string) (*brokerConnection, error) {
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil ||
		parsed.Path != "" || parsed.Fragment != "" || parsed.RawQuery != "" || parsed.ForceQuery {
		return nil, errors.New("a valid HTTPS origin is required for the node image broker")
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(caPEM)) {
		return nil, errors.New("a trusted CA is required for the node image broker")
	}
	parsed.Path = NodeImageBrokerPath
	return &brokerConnection{endpoint: parsed.String(), client: &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Timeout:       15 * time.Second,
	}}, nil
}

// brokerNodeImages binds the executor adapter to one approved image target and
// one Pod identity. The token source is read on each call to allow rotation.
type brokerNodeImages struct {
	broker     *brokerConnection
	cluster    string
	identity   ExecutorIdentity
	target     string
	deployment Images
	token      func() (string, error)
}

// verifyRecovery makes a replacement Pod prove that the original grant still
// exists before it can perform any further Deployment writes.
func (a *brokerNodeImages) verifyRecovery(ctx context.Context, checkpoint ConfigMapCheckpoint) error {
	saved, exists, err := checkpoint.Load(ctx)
	if err != nil || !exists {
		return err
	}
	grant, err := a.call(ctx, ReadNodeImage)
	if err != nil {
		return err
	}
	if !matchesNodeSnapshot(grant, saved.NodeAgent) || (grant.Phase == NodeImageRolledBack && !saved.RollingBack) {
		return ErrNodeImageGrant
	}
	return nil
}

func (a *brokerNodeImages) Read(ctx context.Context) (NodeAgentTarget, error) {
	state, err := a.call(ctx, ReadNodeImage)
	if err != nil {
		return NodeAgentTarget{}, err
	}
	if state.Phase != NodeImageApproved {
		return NodeAgentTarget{}, ErrNodeImageGrant
	}
	return NodeAgentTarget{ClusterUID: string(state.ClusterUID), Before: state.Before}, nil
}

func (a *brokerNodeImages) CompareAndSet(ctx context.Context, snap NodeAgentTarget, from, to string, rollback bool) error {
	var action NodeImageAction
	// The deployment can be rolled back before the node declaration was
	// applied. Even then, explicitly spend the broker grant on rollback.
	switch {
	case !rollback && from == snap.Before && to == a.target:
		action = ApplyNodeImage
	case rollback && from == a.target && to == snap.Before:
		action = RestoreNodeImage
	default:
		return ErrNodeImageGrant
	}
	// The broker re-issues on read a grant that an operator removed. Its
	// baseline must still be this attempt's before the write spends it.
	state, err := a.call(ctx, ReadNodeImage)
	if err != nil {
		return err
	}
	if !matchesNodeSnapshot(state, snap) {
		return ErrNodeImageGrant
	}
	_, err = a.call(ctx, action)
	return err
}

func (a *brokerNodeImages) WaitReady(ctx context.Context, snap NodeAgentTarget, image string) error {
	return wait.PollUntilContextCancel(ctx, 2*time.Second, true, func(ctx context.Context) (bool, error) {
		state, err := a.call(ctx, ObserveNodeRollout)
		if TemporaryAPIError(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !matchesNodeSnapshot(state, snap) {
			return false, ErrNodeImageGrant
		}
		atTarget := state.Phase == NodeImageApplied && image == a.target
		restored := state.Phase == NodeImageRolledBack && image == snap.Before
		return state.Ready && (atTarget || restored), nil
	})
}

func matchesNodeSnapshot(state NodeImageResult, snap NodeAgentTarget) bool {
	return string(state.ClusterUID) == snap.ClusterUID && state.Before == snap.Before
}

func (a *brokerNodeImages) call(ctx context.Context, action NodeImageAction) (NodeImageResult, error) {
	token, err := a.token()
	if err != nil {
		return NodeImageResult{}, err
	}
	payload, _ := json.Marshal(nodeImageRequest{Cluster: a.cluster, Executor: a.identity, Action: action})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.broker.endpoint, bytes.NewReader(payload))
	if err != nil {
		return NodeImageResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	response, err := a.broker.client.Do(req)
	if err != nil {
		return NodeImageResult{}, err
	}
	defer func() { _ = response.Body.Close() }()
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusPreconditionFailed:
		return NodeImageResult{}, ErrBatchAuthority
	case http.StatusUnprocessableEntity:
		return NodeImageResult{}, ErrManagedBaseline
	case http.StatusUnauthorized:
		return NodeImageResult{}, ErrUnverifiedExecutor
	case http.StatusForbidden:
		return NodeImageResult{}, ErrNodeImageGrant
	case http.StatusConflict:
		return NodeImageResult{}, ErrTargetChanged
	case http.StatusBadGateway, http.StatusInternalServerError, http.StatusServiceUnavailable, http.StatusGatewayTimeout, http.StatusTooManyRequests:
		return NodeImageResult{}, apierrors.NewGenericServerResponse(response.StatusCode, "POST", schema.GroupResource{}, "", "node image broker temporarily unavailable", 0, false)
	default:
		return NodeImageResult{}, fmt.Errorf("node image broker returned HTTP %d", response.StatusCode)
	}
	var result NodeImageResult
	if err := json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&result); err != nil {
		return NodeImageResult{}, err
	}
	if result.ClusterUID == "" || result.Before == "" || result.Target != a.target || result.Deployment != a.deployment {
		return NodeImageResult{}, ErrNodeImageGrant
	}
	return result, nil
}
