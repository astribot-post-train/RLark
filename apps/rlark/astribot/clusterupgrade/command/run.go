// Package command dispatches Astribot's dedicated upgrade executor modes.
package command

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/upgrade"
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
	logger := log.GetLogger()
	if brokerConfig := os.Getenv("RLARK_NODE_IMAGE_BROKER_CONFIG"); brokerConfig != "" {
		if err := clusterupgrade.ServeNodeImageBroker(ctx, brokerConfig); err != nil {
			logger.Error(err, "node image broker stopped")
			return true, exitPrecheckFailed
		}
		return true, exitSuccess
	}
	mode := os.Getenv(clusterupgrade.ModeEnv)
	switch mode {
	case "":
		return false, 0
	case clusterupgrade.DriverStock, clusterupgrade.ClusterOnlyMode, clusterupgrade.ManagedNodeMode:
	default:
		logger.Error(fmt.Errorf("unrecognized upgrade execution mode"), "invalid configuration")
		return true, exitPrecheckFailed
	}
	identity := clusterupgrade.ExecutorIdentity{
		ChildUID: os.Getenv(clusterupgrade.ChildUIDEnv), ChildName: os.Getenv(clusterupgrade.ChildNameEnv),
		PodName: os.Getenv(clusterupgrade.PodNameEnv), PodUID: os.Getenv(clusterupgrade.PodUIDEnv),
	}
	if mode == clusterupgrade.DriverStock {
		return true, runLockedStock(ctx, config, identity)
	}
	return true, runImageOnly(ctx, mode, config, identity)
}

func runImageOnly(ctx context.Context, mode string, config *upgrade.Config, identity clusterupgrade.ExecutorIdentity) int {
	logger := log.GetLogger()
	data, err := os.ReadFile(config.DeployConfigPath)
	if err != nil {
		logger.Error(err, "read image-only upgrade config")
		return exitPrecheckFailed
	}
	err = clusterupgrade.RunInCluster(ctx, clusterupgrade.JobRequest{
		ExecutorIdentity: identity,
		Mode:             mode,
		Cluster:          os.Getenv(clusterupgrade.ClusterEnv),
		Deployment:       os.Getenv(clusterupgrade.DeploymentEnv),
		DeployConfig:     string(data),
		AutoRollback:     config.AutoRollback,
		HealthTimeout:    config.HealthCheckTimeout,
	})
	if err != nil {
		logger.Error(err, "image-only upgrade completed with an error")
		clusterupgrade.WriteJobDiagnostic(err)
		if clusterupgrade.Interrupted(ctx, err) {
			return exitExecutorInterrupted
		}
	}
	return exitCode(err)
}

func runLockedStock(ctx context.Context, config *upgrade.Config, identity clusterupgrade.ExecutorIdentity) int {
	logger := log.GetLogger()
	fromState := os.Getenv(clusterupgrade.ConfigFromStateEnv) == "1"
	var requested []byte
	if !fromState {
		var err error
		requested, err = os.ReadFile(config.DeployConfigPath)
		if err != nil {
			logger.Error(err, "read locked stock deploy config")
			return exitPrecheckFailed
		}
	}
	stock, err := clusterupgrade.HoldStockInCluster(ctx, identity)
	if err != nil {
		logger.Error(err, "acquire stock upgrade lease")
		clusterupgrade.WriteJobDiagnostic(err)
		if clusterupgrade.Interrupted(ctx, err) {
			return exitExecutorInterrupted
		}
		return exitPrecheckFailed
	}
	err = stock.Run(string(requested), fromState, config.AutoRollback, func(effective, baseline string) (clusterupgrade.StockOperations, error) {
		config.Locked = &upgrade.LockedStock{DeployConfig: effective, RollbackConfig: baseline, CheckWrite: stock.Check}
		return upgrade.NewUpgrader(config)
	})
	if stock.Finish(ctx, err) {
		return exitExecutorInterrupted
	}
	if err == nil {
		logger.Info("stock upgrade completed successfully")
	} else {
		logger.Error(err, "stock upgrade completed with an error")
		clusterupgrade.WriteJobDiagnostic(err)
	}
	return exitCode(err)
}

// exitCode maps a finished executor result onto the Job's Pod failure policy.
func exitCode(err error) int {
	switch {
	case err == nil:
		return exitSuccess
	case errors.Is(err, clusterupgrade.ErrRolledBack):
		return exitRolledBack
	case errors.Is(err, clusterupgrade.ErrRollbackFailed):
		return exitRollbackFailed
	default:
		return exitUpgradeFailed
	}
}
