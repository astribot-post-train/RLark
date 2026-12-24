package nodeimage

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"k8s.io/apimachinery/pkg/util/wait"
)

func readBrokerToken() (string, error) {
	data, err := os.ReadFile(clusterupgrade.BrokerTokenMount + "/token")
	return strings.TrimSpace(string(data)), err
}

// brokerClient binds the executor adapter to one approved image plan and
// one Pod identity. The token source is read on each call to allow rotation.
type brokerClient struct {
	endpoint   string
	http       *http.Client
	cluster    string
	identity   clusterupgrade.ExecutorIdentity
	plan       clusterupgrade.ImagePlan
	token      func() (string, error)
	checkLease func(context.Context) error
}

// Connect is the node Agent adapter of an attempt under a managed member policy.
func Connect(ctx context.Context, broker clusterupgrade.BrokerTrust, request clusterupgrade.JobRequest,
	plan clusterupgrade.ImagePlan, checkpoint clusterupgrade.ConfigMapCheckpoint) (clusterupgrade.NodeAgentImages, error) {
	client := newBrokerClient(broker, request, plan, checkpoint.CheckLease)
	return client, client.verifyRecovery(ctx, checkpoint)
}

func newBrokerClient(broker clusterupgrade.BrokerTrust, request clusterupgrade.JobRequest,
	plan clusterupgrade.ImagePlan, checkLease func(context.Context) error) *brokerClient {
	return &brokerClient{
		endpoint: broker.Origin.JoinPath(brokerPath).String(),
		http: &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: broker.Roots},
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Timeout:       15 * time.Second,
		},
		cluster: request.Cluster, identity: request.ExecutorIdentity, plan: plan, token: readBrokerToken, checkLease: checkLease,
	}
}

// verifyRecovery makes a replacement Pod prove that the original grant still
// exists before it can perform any further Deployment writes.
func (c *brokerClient) verifyRecovery(ctx context.Context, checkpoint clusterupgrade.ConfigMapCheckpoint) error {
	saved, exists, err := checkpoint.Load(ctx)
	if err != nil || !exists {
		return err
	}
	grant, err := c.call(ctx, readImage, &saved.NodeAgent)
	if err != nil {
		return err
	}
	if grant.Phase == grantRolledBack && !saved.RollingBack {
		return errNoGrant
	}
	return nil
}

func (c *brokerClient) Read(ctx context.Context) (clusterupgrade.NodeAgentTarget, error) {
	state, err := c.call(ctx, readImage, nil)
	if err != nil {
		return clusterupgrade.NodeAgentTarget{}, err
	}
	// Without a baseline there would be nothing to restore.
	if state.Phase != grantApproved || state.Before == "" {
		return clusterupgrade.NodeAgentTarget{}, errNoGrant
	}
	return clusterupgrade.NodeAgentTarget{ClusterUID: string(state.ClusterUID), Before: state.Before}, nil
}

func (c *brokerClient) Apply(ctx context.Context, snap clusterupgrade.NodeAgentTarget) error {
	return c.spendGrant(ctx, snap, applyImage)
}

// Restore spends the broker grant even when the Deployment is rolled back
// before the node declaration was applied.
func (c *brokerClient) Restore(ctx context.Context, snap clusterupgrade.NodeAgentTarget) error {
	return c.spendGrant(ctx, snap, restoreImage)
}

func (c *brokerClient) spendGrant(ctx context.Context, snap clusterupgrade.NodeAgentTarget, action imageAction) error {
	if err := c.checkLease(ctx); err != nil {
		return err
	}
	// The broker re-issues on read a grant that an operator removed. Its
	// baseline must still be this attempt's before the write spends it.
	if _, err := c.call(ctx, readImage, &snap); err != nil {
		return err
	}
	_, err := c.call(ctx, action, &snap)
	return err
}

func (c *brokerClient) WaitReady(ctx context.Context, snap clusterupgrade.NodeAgentTarget, image string) error {
	return wait.PollUntilContextCancel(ctx, 2*time.Second, true, func(ctx context.Context) (bool, error) {
		state, err := c.call(ctx, observeRollout, &snap)
		if clusterupgrade.TemporaryAPIError(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		atTarget := state.Phase == grantApplied && image == c.plan.NodeImage
		restored := state.Phase == grantRolledBack && image == snap.Before
		return state.Ready && (atTarget || restored), nil
	})
}

// call refuses an answer for another plan, or for another baseline than the
// attempt recorded; recorded is nil until there is one.
func (c *brokerClient) call(ctx context.Context, action imageAction, recorded *clusterupgrade.NodeAgentTarget) (imageResult, error) {
	token, err := c.token()
	if err != nil {
		return imageResult{}, err
	}
	payload, _ := json.Marshal(imageRequest{Cluster: c.cluster, Executor: c.identity, Action: action})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(payload))
	if err != nil {
		return imageResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	response, err := c.http.Do(req)
	if err != nil {
		return imageResult{}, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return imageResult{}, readBrokerError(response.StatusCode)
	}
	var result imageResult
	if err := json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&result); err != nil {
		return imageResult{}, err
	}
	samePlan := result.Target == c.plan.NodeImage && result.Deployment == c.plan.Target
	answered := clusterupgrade.NodeAgentTarget{ClusterUID: string(result.ClusterUID), Before: result.Before}
	if !samePlan || (recorded != nil && answered != *recorded) {
		return imageResult{}, errNoGrant
	}
	return result, nil
}
