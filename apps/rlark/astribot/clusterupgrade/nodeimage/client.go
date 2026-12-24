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
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/memberlease"
	"k8s.io/apimachinery/pkg/util/wait"
)

func readBrokerToken() (string, error) {
	data, err := os.ReadFile(clusterupgrade.BrokerTokenMount + "/token")
	return strings.TrimSpace(string(data)), err
}

// Client is the node Agent adapter of one attempt under a managed member policy.
type Client struct {
	endpoint   string
	http       *http.Client
	request    imageRequest
	checkLease func(context.Context) error
	// token is read on each call to allow rotation.
	token func() (string, error)
}

func NewClient(broker clusterupgrade.BrokerTrust, cluster string, executor memberlease.ExecutorIdentity,
	plan clusterupgrade.ImagePlan, checkLease func(context.Context) error) *Client {
	return &Client{
		endpoint: broker.Origin.JoinPath(brokerPath).String(),
		http: &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: broker.Roots},
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Timeout:       15 * time.Second,
		},
		request:    imageRequest{Cluster: cluster, Executor: executor, Plan: plan},
		checkLease: checkLease, token: readBrokerToken,
	}
}

// VerifyRecovery makes a replacement Pod prove that the original grant still
// exists before it can perform any further Deployment writes.
func (c *Client) VerifyRecovery(ctx context.Context, recorded NodeAgentTarget, rollingBack bool) error {
	grant, err := c.call(ctx, readImage, &recorded)
	if err == nil && grant.Phase == grantRolledBack && !rollingBack {
		return errNoGrant
	}
	return err
}

func (c *Client) Read(ctx context.Context) (NodeAgentTarget, error) {
	state, err := c.call(ctx, readImage, nil)
	if err != nil {
		return NodeAgentTarget{}, err
	}
	if state.Phase != grantApproved {
		return NodeAgentTarget{}, errNoGrant
	}
	return state.Baseline, nil
}

func (c *Client) Apply(ctx context.Context, snap NodeAgentTarget) error {
	return c.spendGrant(ctx, snap, applyImage)
}

// Restore spends the broker grant even when the Deployment is rolled back
// before the node declaration was applied.
func (c *Client) Restore(ctx context.Context, snap NodeAgentTarget) error {
	return c.spendGrant(ctx, snap, restoreImage)
}

func (c *Client) spendGrant(ctx context.Context, snap NodeAgentTarget, action imageAction) error {
	if err := c.checkLease(ctx); err != nil {
		return err
	}
	_, err := c.call(ctx, action, &snap)
	return err
}

func (c *Client) WaitReady(ctx context.Context, snap NodeAgentTarget, image string) error {
	return wait.PollUntilContextCancel(ctx, 2*time.Second, true, func(ctx context.Context) (bool, error) {
		state, err := c.call(ctx, observeRollout, &snap)
		if memberlease.TemporaryAPIError(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		atTarget := state.Phase == grantApplied && image == c.request.Plan.NodeImage
		restored := state.Phase == grantRolledBack && image == snap.Before
		return state.Ready && (atTarget || restored), nil
	})
}

// call has recorded nil until the attempt has recorded a baseline.
func (c *Client) call(ctx context.Context, action imageAction, recorded *NodeAgentTarget) (imageResult, error) {
	token, err := c.token()
	if err != nil {
		return imageResult{}, err
	}
	request := c.request
	request.Action, request.Recorded = action, recorded
	payload, _ := json.Marshal(request)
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
	err = json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&result)
	return result, err
}
