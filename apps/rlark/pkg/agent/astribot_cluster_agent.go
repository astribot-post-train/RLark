package agent

import (
	"cmp"
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/fields"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeagent"
	"github.com/rlinf/rlark/apps/rlark/astribot/resident"
	"github.com/rlinf/rlark/apps/rlark/astribot/rollout"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/base"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/rlarkadm/constants"
)

// astribotManagementOptions makes the management manager's options the site's. The agent serves its metrics and
// probes itself, the same in every mode, so the manager serves none. And the agent may read only its own Cluster
// (named as its namespace); a list of every Cluster would be refused.
func astribotManagementOptions(clusterID string, options ctrl.Options) ctrl.Options {
	options.Metrics = metricsserver.Options{BindAddress: "0"}
	options.Cache.ByObject = map[client.Object]cache.ByObject{
		&rlarkv1alpha1.Cluster{}: {Field: fields.OneTermEqualSelector("metadata.name", clusterID)},
	}
	return options
}

// prepareAstribot sets up our controllers of the cluster agent: the node Agents, the resident PriorityClass and the
// rollout of RLark's DaemonSets. It also asks for the first watches of both sides, before the managers start, so "every
// informer has synced" cannot be true while a controller has yet to ask for its own.
func (c *clusterAgent) prepareAstribot(ctx context.Context, management, local ctrl.Manager, bc base.Controller) error {
	nodeAgents, err := c.nodeAgentReconciler(bc)
	if err != nil {
		return err
	}
	if err := nodeAgents.Setup(management, local); err != nil {
		return fmt.Errorf("setup node Agent controller: %w", err)
	}
	if err := local.Add(&resident.PriorityClass{Local: bc.LocalKubeClient}); err != nil {
		return fmt.Errorf("setup resident PriorityClass: %w", err)
	}
	if err := (&rollout.Updater{Local: local.GetClient(), Now: time.Now}).Setup(local); err != nil {
		return fmt.Errorf("setup DaemonSet rollout controller: %w", err)
	}
	if err := askForWatches(ctx, management.GetCache(), "the management plane",
		&rlarkv1alpha1.Cluster{}, &rlarkv1alpha1.Task{}, &rlarkv1alpha1.Node{}, &rlarkv1alpha1.Pod{}, &rlarkv1alpha1.Addon{}); err != nil {
		return err
	}
	return askForWatches(ctx, local.GetCache(), "the cluster", &corev1.Node{}, &corev1.Pod{}, &appsv1.DaemonSet{})
}

// startManagers runs both managers; the agent is ready once the first watches of both have synced.
func (c *clusterAgent) startManagers(ctx context.Context, management, local ctrl.Manager) error {
	return startTogether(ctx, management.Start, local.Start, func(ctx context.Context) error {
		if management.GetCache().WaitForCacheSync(ctx) && local.GetCache().WaitForCacheSync(ctx) {
			log.FromContext(ctx).WithName("clusterAgent").Info("the first watches of the management plane and of the cluster have synced; the agent is ready")
			c.a.ready.set(partClusterWatches, true)
		}
		<-ctx.Done()
		return nil
	})
}

// nodeAgentReconciler keeps the cluster's node Agents. They connect as this agent does; without its own SSH address
// they take the Server's SSH port on the host of --server-address, as rlarkadm renders it.
func (c *clusterAgent) nodeAgentReconciler(bc base.Controller) (*nodeagent.Reconciler, error) {
	serverURL, err := url.Parse(c.a.config.ClientConfig.ServerAddress)
	if err != nil {
		return nil, fmt.Errorf("parse server address: %w", err)
	}
	sshAddress := cmp.Or(c.a.config.RLarkServerSSHAddress, fmt.Sprintf("client@%s:%d", serverURL.Hostname(), constants.ServerSSHPort))
	return &nodeagent.Reconciler{
		Management:  bc.ManagementClient,
		ClusterName: bc.ManagementNamespace,
		Local:       bc.LocalKubeClient,
		Namespace:   os.Getenv("POD_NAMESPACE"),
		PodName:     os.Getenv("POD_NAME"),
		LookupHost:  net.LookupHost,
		Connection: nodeagent.Connection{
			AgentType:             bc.AgentType,
			ServerAddress:         c.a.config.ClientConfig.ServerAddress,
			ServerHostname:        c.a.config.ClientConfig.ServerHostname,
			CACert:                c.a.config.ClientConfig.CAPath,
			ClientCert:            c.a.config.ClientConfig.ClientCertPath,
			ClientKey:             c.a.config.ClientConfig.ClientKeyPath,
			InsecureSkipTLSVerify: c.a.config.ClientConfig.InsecureSkipTLSVerify,
			SSHAddress:            sshAddress,
			SSHHostKey:            c.a.config.RLarkServerSSHHostKey,
		},
	}, nil
}

func askForWatches(ctx context.Context, informers cache.Cache, side string, objects ...client.Object) error {
	for _, object := range objects {
		if _, err := informers.GetInformer(ctx, object, cache.BlockUntilSynced(false)); err != nil {
			return fmt.Errorf("watch %T of %s: %w", object, side, err)
		}
	}
	return nil
}
