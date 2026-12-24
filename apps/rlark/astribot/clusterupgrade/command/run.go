// Package command dispatches Astribot's dedicated upgrade executor modes.
package command

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/upgrade"
	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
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
	brokerConfig := os.Getenv(clusterupgrade.BrokerConfigEnv)
	locked := os.Getenv(clusterupgrade.StockLockEnv) == "1"
	switch {
	case brokerConfig != "":
		return true, serveBroker(ctx, brokerConfig)
	case mode == clusterupgrade.DriverStock && locked:
		return true, runLockedStock(ctx, ConfigFromEnv(true), executorIdentity())
	case mode == "", mode == clusterupgrade.DriverStock:
		return false, 0
	case mode == clusterupgrade.ClusterOnlyMode, mode == clusterupgrade.ManagedNodeMode:
		return true, runImageOnly(ctx, mode, ConfigFromEnv(true), executorIdentity())
	}
	log.GetLogger().Error(errors.New("unrecognized upgrade execution mode"), "invalid configuration")
	return true, ExitPrecheckFailed
}

func serveBroker(ctx context.Context, config string) int {
	if err := clusterupgrade.ServeNodeImageBroker(ctx, config); err != nil {
		log.GetLogger().Error(err, "node image broker stopped")
		return ExitPrecheckFailed
	}
	return ExitSuccess
}

func executorIdentity() clusterupgrade.ExecutorIdentity {
	return clusterupgrade.ExecutorIdentity{
		ChildUID: os.Getenv(clusterupgrade.ChildUIDEnv), ChildName: os.Getenv(clusterupgrade.ChildNameEnv),
		PodName: os.Getenv(clusterupgrade.PodNameEnv), PodUID: os.Getenv(clusterupgrade.PodUIDEnv),
	}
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
	request := clusterupgrade.JobRequest{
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
		err = clusterupgrade.RunImageJob(ctx, member, reader, request)
	}
	if err != nil {
		return fail(ctx, err, "image-only upgrade completed with an error", exitCode(err))
	}
	return ExitSuccess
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
	var stock *clusterupgrade.LockedStock
	member, reader, err := inClusterClients()
	if err == nil {
		stock, err = clusterupgrade.HoldStock(ctx, member, reader, identity)
	}
	if err != nil {
		return fail(ctx, err, "acquire stock upgrade lease", ExitPrecheckFailed)
	}
	request := clusterupgrade.StockRequest{DeployConfig: string(requested), ConfigFromState: fromState, AutoRollback: config.AutoRollback}
	err = stock.Run(request, func(effective, baseline string) (clusterupgrade.StockOperations, error) {
		config.StockDeployConfig = &effective
		config.StockRollbackConfig = &baseline
		config.CheckStockWrite = stock.Check
		return upgrade.NewUpgrader(config)
	})
	if stock.Finish(ctx, err, "release stock member upgrade lease") {
		return ExitExecutorInterrupted
	}
	if err != nil {
		// The Lease is released: a signal from now on cannot make the result resumable.
		return fail(context.WithoutCancel(ctx), err, "stock upgrade completed with an error", exitCode(err))
	}
	logger.Info("stock upgrade completed successfully")
	return ExitSuccess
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
	if clusterupgrade.Interrupted(ctx, err) {
		return ExitExecutorInterrupted
	}
	return code
}

// exitCode maps a final executor error onto the Job's Pod failure policy.
func exitCode(err error) int {
	switch {
	case errors.Is(err, clusterupgrade.ErrRolledBack):
		return ExitRolledBack
	case errors.Is(err, clusterupgrade.ErrRollbackFailed):
		return ExitRollbackFailed
	default:
		return ExitUpgradeFailed
	}
}
