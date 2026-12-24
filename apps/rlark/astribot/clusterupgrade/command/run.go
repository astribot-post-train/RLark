// Package command dispatches Astribot's dedicated upgrade executor modes.
package command

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/upgrade"
	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
)

const (
	ExitSuccess             = 0
	ExitUpgradeFailed       = 1
	ExitRolledBack          = 2
	ExitRollbackFailed      = 3
	ExitPrecheckFailed      = 4
	ExitExecutorInterrupted = 143
)

// Run handles an Astribot execution mode and returns whether it selected one.
func Run(ctx context.Context, mode string) (bool, int) {
	logger := log.GetLogger()
	if brokerConfig := os.Getenv("RLARK_NODE_IMAGE_BROKER_CONFIG"); brokerConfig != "" {
		if err := clusterupgrade.ServeNodeImageBroker(ctx, brokerConfig); err != nil {
			logger.Error(err, "node image broker stopped")
			return true, ExitPrecheckFailed
		}
		return true, ExitSuccess
	}
	switch mode {
	case "":
		return false, 0
	case clusterupgrade.DriverStock:
		if os.Getenv(clusterupgrade.StockLockEnv) != "1" {
			return false, 0
		}
	case clusterupgrade.ClusterOnlyMode, clusterupgrade.ManagedNodeMode:
	default:
		logger.Error(fmt.Errorf("unrecognized upgrade execution mode"), "invalid configuration")
		return true, ExitPrecheckFailed
	}
	config := ConfigFromEnv(true)
	identity := clusterupgrade.ExecutorIdentity{
		ChildUID: os.Getenv(clusterupgrade.ChildUIDEnv), ChildName: os.Getenv(clusterupgrade.ChildNameEnv),
		PodName: os.Getenv(clusterupgrade.PodNameEnv), PodUID: os.Getenv(clusterupgrade.PodUIDEnv),
	}
	if mode == clusterupgrade.DriverStock {
		return true, runLockedStock(ctx, config, identity)
	}
	return true, runImageOnly(ctx, mode, config, identity)
}

// ConfigFromEnv is what the Agent's Job hands to every executor, the stock installer included.
func ConfigFromEnv(stockDataPlane bool) *upgrade.Config {
	return &upgrade.Config{
		StockDataPlane:      stockDataPlane,
		DeployConfigPath:    utils.GetEnv("DEPLOY_CONFIG", "/etc/rlark/deploy-config.yaml"),
		RollbackConfigPath:  utils.GetEnv("ROLLBACK_CONFIG", "/etc/rlark/rollback-deploy-config.yaml"),
		AutoRollback:        utils.GetEnvBool("AUTO_ROLLBACK", true),
		HealthCheckTimeout:  utils.GetEnvDuration("HEALTH_CHECK_TIMEOUT", 5*time.Minute),
		HealthCheckInterval: utils.GetEnvDuration("HEALTH_CHECK_INTERVAL", 10*time.Second),
	}
}

func runImageOnly(ctx context.Context, mode string, config *upgrade.Config, identity clusterupgrade.ExecutorIdentity) int {
	logger := log.GetLogger()
	data, err := os.ReadFile(config.DeployConfigPath)
	if err != nil {
		logger.Error(err, "read image-only upgrade config")
		return ExitPrecheckFailed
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
			return ExitExecutorInterrupted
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
			return ExitPrecheckFailed
		}
	}
	stock, err := clusterupgrade.HoldStockInCluster(ctx, identity)
	if err != nil {
		logger.Error(err, "acquire stock upgrade lease")
		clusterupgrade.WriteJobDiagnostic(err)
		if clusterupgrade.Interrupted(ctx, err) {
			return ExitExecutorInterrupted
		}
		return ExitPrecheckFailed
	}
	err = stock.Run(string(requested), fromState, config.AutoRollback, func(effective, baseline string) (clusterupgrade.StockOperations, error) {
		config.StockDeployConfig = &effective
		config.StockRollbackConfig = &baseline
		config.CheckStockWrite = stock.Check
		return upgrade.NewUpgrader(config)
	})
	if stock.Finish(ctx, err, "release stock member upgrade lease") {
		return ExitExecutorInterrupted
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
		return ExitSuccess
	case errors.Is(err, clusterupgrade.ErrRolledBack):
		return ExitRolledBack
	case errors.Is(err, clusterupgrade.ErrRollbackFailed):
		return ExitRollbackFailed
	default:
		return ExitUpgradeFailed
	}
}
