// Package command dispatches Astribot's dedicated upgrade executor modes.
package command

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/imageupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/lockedstock"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/memberlease"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/nodeimage"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/upgrade"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	exitSuccess             = 0
	exitUpgradeFailed       = 1
	exitRolledBack          = 2
	exitRollbackFailed      = 3
	exitPrecheckFailed      = 4
	exitExecutorInterrupted = 143
)

// Run handles an Astribot execution mode and returns whether it selected one.
func Run(ctx context.Context, config *upgrade.Config) (bool, int) {
	brokerConfig := os.Getenv(nodeimage.BrokerConfigEnv)
	mode := os.Getenv(clusterupgrade.ModeEnv)
	switch {
	case brokerConfig != "":
		if err := nodeimage.Serve(ctx, brokerConfig); err != nil {
			log.GetLogger().Error(err, "node image broker stopped")
			return true, exitPrecheckFailed
		}
		return true, exitSuccess
	case mode == "":
		return false, 0
	case mode == clusterupgrade.DriverStock:
		return true, runLockedStock(ctx, config, executorIdentity())
	case mode == clusterupgrade.ClusterOnlyMode, mode == clusterupgrade.ManagedNodeMode:
		return true, runImageOnly(ctx, mode, config, executorIdentity())
	}
	log.GetLogger().Error(errors.New("unrecognized upgrade execution mode"), "invalid configuration")
	return true, exitPrecheckFailed
}

func executorIdentity() memberlease.ExecutorIdentity {
	return memberlease.ExecutorIdentity{
		ChildUID: os.Getenv(clusterupgrade.ChildUIDEnv), ChildName: os.Getenv(clusterupgrade.ChildNameEnv),
		PodName: os.Getenv(clusterupgrade.PodNameEnv), PodUID: os.Getenv(clusterupgrade.PodUIDEnv),
	}
}

func runImageOnly(ctx context.Context, mode string, config *upgrade.Config,
	identity memberlease.ExecutorIdentity) int {
	data, err := os.ReadFile(config.DeployConfigPath)
	if err != nil {
		log.GetLogger().Error(err, "read image-only upgrade config")
		return exitPrecheckFailed
	}
	request := imageupgrade.Request{
		ExecutorIdentity: identity,
		Mode:             mode,
		Cluster:          os.Getenv(clusterupgrade.ClusterEnv),
		Deployment:       os.Getenv(clusterupgrade.DeploymentEnv),
		DeployConfig:     string(data),
		AutoRollback:     config.AutoRollback,
		HealthTimeout:    config.HealthCheckTimeout,
	}
	member, reader, err := inClusterClients()
	if err == nil {
		err = imageupgrade.Run(ctx, member, reader, request)
	}
	if err != nil {
		return fail(ctx, err, "image-only upgrade completed with an error", exitCode(err))
	}
	return exitSuccess
}

func runLockedStock(ctx context.Context, config *upgrade.Config, identity memberlease.ExecutorIdentity) int {
	logger := log.GetLogger()
	fromState := os.Getenv(clusterupgrade.ConfigFromStateEnv) == "1"
	var requested []byte
	var err error
	if !fromState {
		if requested, err = os.ReadFile(config.DeployConfigPath); err != nil {
			logger.Error(err, "read locked stock deploy config")
			return exitPrecheckFailed
		}
	}
	var stock *lockedstock.LockedStock
	member, reader, err := inClusterClients()
	if err == nil {
		stock, err = lockedstock.Hold(ctx, member, reader, identity)
	}
	if err != nil {
		return fail(ctx, err, "acquire stock upgrade lease", exitPrecheckFailed)
	}
	request := lockedstock.Request{
		DeployConfig: string(requested), ConfigFromState: fromState, AutoRollback: config.AutoRollback,
	}
	err = stock.Finish(stock.Run(request, func(effective, baseline string) (lockedstock.Operations, error) {
		config.Locked = &upgrade.LockedStock{DeployConfig: effective, RollbackConfig: baseline, CheckWrite: stock.Check}
		return upgrade.NewUpgrader(config)
	}), "release stock member upgrade lease")
	if errors.Is(err, memberlease.ErrExecutorInterrupted) {
		return exitExecutorInterrupted
	}
	if err != nil {
		// The Lease is released: a signal from now on cannot make the result resumable.
		return fail(context.WithoutCancel(ctx), err, "stock upgrade completed with an error", exitCode(err))
	}
	logger.Info("stock upgrade completed successfully")
	return exitSuccess
}

func inClusterClients() (kubernetes.Interface, client.Reader, error) {
	config, err := rest.InClusterConfig()
	if err != nil {
		return nil, nil, err
	}
	config.Timeout = 15 * time.Second
	member, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, nil, err
	}
	reader, err := client.New(config, client.Options{})
	return member, reader, err
}

// fail reports err and returns code, or the code that lets the Job's next Pod resume an interrupted attempt.
func fail(ctx context.Context, err error, message string, code int) int {
	log.GetLogger().Error(err, message)
	clusterupgrade.WriteJobDiagnostic(err)
	if memberlease.Interrupted(ctx, err) {
		return exitExecutorInterrupted
	}
	return code
}

// exitCode maps a final executor error onto the Job's Pod failure policy.
func exitCode(err error) int {
	switch {
	case errors.Is(err, clusterupgrade.ErrRolledBack):
		return exitRolledBack
	case errors.Is(err, clusterupgrade.ErrRollbackFailed):
		return exitRollbackFailed
	default:
		return exitUpgradeFailed
	}
}
