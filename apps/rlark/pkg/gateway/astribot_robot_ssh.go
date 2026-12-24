package gateway

import (
	"cmp"
	"context"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"

	"github.com/rlinf/rlark/apps/rlark/astribot/robotssh"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

// handleRobotSSH answers GET /robot-ssh: every node's keys (format=json, the default), an ssh_config or the known_hosts
// lines for them.
func (g *Gateway) handleRobotSSH(c *gin.Context) {
	robots, err := robotssh.List(c.Request.Context(), g.kubeClient.RlinfV1alpha1().Nodes(""))
	if err != nil {
		respondKubeError(c, fmt.Sprintf("list nodes: %v", err), err)
		return
	}
	// A cluster that joined since the keys last changed gets them now.
	g.deliverSSHKeysToRobots(c.Request.Context())
	switch c.DefaultQuery("format", "json") {
	case "json":
		c.JSON(http.StatusOK, gin.H{"items": robots})
	case "ssh_config":
		c.String(http.StatusOK, "%s", robotssh.Config(robots))
	case "known_hosts":
		c.String(http.StatusOK, "%s", robotssh.KnownHosts(robots))
	default:
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "format is json, ssh_config or known_hosts")
	}
}

// deliverSSHKeysToRobots follows a change of the SSH key page. The change stands where the nodes cannot be given
// it now: the next read of the nodes' keys delivers it.
func (g *Gateway) deliverSSHKeysToRobots(ctx context.Context) {
	if err := g.syncRobotSSHKeys(ctx); err != nil {
		log.FromContext(ctx).Error(err, "Cannot deliver the operators' ssh keys to the nodes")
	}
}

// syncRobotSSHKeys delivers the SSH key page's keys to every cluster there is.
func (g *Gateway) syncRobotSSHKeys(ctx context.Context) error {
	secret, err := g.getSSHKeySecret(ctx)
	if err != nil {
		return err
	}
	registered, err := g.registeredClusters(ctx)
	if err != nil || len(registered) == 0 {
		return err
	}
	var clusters []string
	for _, cluster := range registered {
		clusters = append(clusters, cluster.Name)
	}
	return robotssh.Deliver(ctx, g.jobSecrets(), parseSSHKeysFromSecret(cmp.Or(secret, &corev1.Secret{})), clusters)
}
