package clusterupgrade

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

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
	bareHTTPS := err == nil && parsed.Hostname() != "" && *parsed == url.URL{Scheme: "https", Host: parsed.Host}
	if !bareHTTPS {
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

// brokerNodeImages binds the executor adapter to one approved image plan and
// one Pod identity. The token source is read on each call to allow rotation.
type brokerNodeImages struct {
	broker     *brokerConnection
	cluster    string
	identity   ExecutorIdentity
	plan       ImagePlan
	token      func() (string, error)
	checkLease func(context.Context) error
}

// verifyRecovery makes a replacement Pod prove that the original grant still
// exists before it can perform any further Deployment writes.
func (a *brokerNodeImages) verifyRecovery(ctx context.Context, checkpoint ConfigMapCheckpoint) error {
	saved, exists, err := checkpoint.Load(ctx)
	if err != nil || !exists {
		return err
	}
	grant, err := a.call(ctx, ReadNodeImage, &saved.NodeAgent)
	if err != nil {
		return err
	}
	if grant.Phase == NodeImageRolledBack && !saved.RollingBack {
		return ErrNodeImageGrant
	}
	return nil
}

func (a *brokerNodeImages) Read(ctx context.Context) (NodeAgentTarget, error) {
	state, err := a.call(ctx, ReadNodeImage, nil)
	if err != nil {
		return NodeAgentTarget{}, err
	}
	// Without a baseline there would be nothing to restore.
	if state.Phase != NodeImageApproved || state.Before == "" {
		return NodeAgentTarget{}, ErrNodeImageGrant
	}
	return NodeAgentTarget{ClusterUID: string(state.ClusterUID), Before: state.Before}, nil
}

func (a *brokerNodeImages) Apply(ctx context.Context, snap NodeAgentTarget) error {
	return a.spendGrant(ctx, snap, ApplyNodeImage)
}

// Restore spends the broker grant even when the Deployment is rolled back
// before the node declaration was applied.
func (a *brokerNodeImages) Restore(ctx context.Context, snap NodeAgentTarget) error {
	return a.spendGrant(ctx, snap, RestoreNodeImage)
}

func (a *brokerNodeImages) spendGrant(ctx context.Context, snap NodeAgentTarget, action NodeImageAction) error {
	if err := a.checkLease(ctx); err != nil {
		return err
	}
	// The broker re-issues on read a grant that an operator removed. Its
	// baseline must still be this attempt's before the write spends it.
	if _, err := a.call(ctx, ReadNodeImage, &snap); err != nil {
		return err
	}
	_, err := a.call(ctx, action, &snap)
	return err
}

func (a *brokerNodeImages) WaitReady(ctx context.Context, snap NodeAgentTarget, image string) error {
	return wait.PollUntilContextCancel(ctx, 2*time.Second, true, func(ctx context.Context) (bool, error) {
		state, err := a.call(ctx, ObserveNodeRollout, &snap)
		if TemporaryAPIError(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		atTarget := state.Phase == NodeImageApplied && image == a.plan.NodeImage
		restored := state.Phase == NodeImageRolledBack && image == snap.Before
		return state.Ready && (atTarget || restored), nil
	})
}

// call refuses an answer for another plan, or for another baseline than the
// attempt recorded; recorded is nil until there is one.
func (a *brokerNodeImages) call(ctx context.Context, action NodeImageAction, recorded *NodeAgentTarget) (NodeImageResult, error) {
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
	if response.StatusCode != http.StatusOK {
		return NodeImageResult{}, readBrokerError(response.StatusCode)
	}
	var result NodeImageResult
	if err := json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&result); err != nil {
		return NodeImageResult{}, err
	}
	samePlan := result.Target == a.plan.NodeImage && result.Deployment == a.plan.Target
	answered := NodeAgentTarget{ClusterUID: string(result.ClusterUID), Before: result.Before}
	if !samePlan || (recorded != nil && answered != *recorded) {
		return NodeImageResult{}, ErrNodeImageGrant
	}
	return result, nil
}
