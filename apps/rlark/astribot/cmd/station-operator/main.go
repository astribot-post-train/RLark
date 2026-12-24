package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/httpdrain"
	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationops"
	"github.com/rlinf/rlark/apps/rlark/astribot/submission"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/tools/clientcmd"
)

type options struct {
	mode, address, kubeconfig, publicKeyFile string
	// The namespaces of the stores, which must differ.
	readers, writers, commands, results, restarts, holds string
}

func main() {
	var o options
	flag.StringVar(&o.mode, "mode", "", "gateway or dispatcher")
	flag.StringVar(&o.address, "addr", ":8094", "private station gateway listen address")
	flag.StringVar(&o.kubeconfig, "kubeconfig", "", "dedicated management Kubernetes credential")
	flag.StringVar(&o.readers, "read-credentials", "station-operator-reader-credentials", "member kubeconfig reader namespace")
	flag.StringVar(&o.writers, "write-credentials", "station-operator-writer-credentials", "member kubeconfig intent writer namespace")
	flag.StringVar(&o.commands, "commands", "station-operator-commands", "immutable station commands namespace")
	flag.StringVar(&o.results, "results", "station-operator-results", "device delivery receipt namespace")
	flag.StringVar(&o.restarts, "restarts", "station-operator-restarts", "per-Node restart reservations namespace")
	flag.StringVar(&o.holds, "holds", "station-operator-holds", "station hold lease namespace")
	flag.StringVar(&o.publicKeyFile, "public-key", "", "station IAM Ed25519 public verification key")
	flag.Parse()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, o); err != nil {
		slog.Error("station operator stopped", "error", err)
		os.Exit(1)
	}
}

func (o options) validate() error {
	if o.kubeconfig == "" || (o.mode != "gateway" && o.mode != "dispatcher") {
		return errors.New("explicit kubeconfig and gateway or dispatcher mode are required")
	}
	stores := map[string]struct{}{}
	for _, namespace := range []string{o.readers, o.writers, o.commands, o.results, o.holds, o.restarts} {
		if _, exists := stores[namespace]; exists || namespace == "" {
			return errors.New("the command, result, restart, hold, reader and writer stores require distinct namespaces")
		}
		stores[namespace] = struct{}{}
	}
	return nil
}

func run(ctx context.Context, o options) error {
	if err := o.validate(); err != nil {
		return err
	}
	config, err := clientcmd.BuildConfigFromFlags("", o.kubeconfig)
	if err != nil {
		return fmt.Errorf("load station management identity: %w", err)
	}
	config.Timeout = 8 * time.Second
	// A command or hold renewal costs about a dozen management calls, and holds share the client with the largest
	// batch. The load is bounded by how many are delivered at once; this limit must not delay a hold past its lease.
	config.QPS, config.Burst = 200, 200
	management, err := dynamic.NewForConfig(config)
	if err != nil {
		return err
	}
	core, err := kubernetes.NewForConfig(config)
	if err != nil {
		return err
	}
	targets := stationops.KubernetesTargets{
		Management: management, Members: stationidentity.NewKubernetesClusterRegistry(management, core, o.readers),
		Scope: core.CoreV1().ConfigMaps(identity.StationOperatorNamespace),
	}
	commands := core.CoreV1().ConfigMaps(o.commands)
	holds := core.CoreV1().ConfigMaps(o.holds)
	results := stationops.KubernetesExecutionJournal{Results: core.CoreV1().ConfigMaps(o.results)}
	if o.mode == "dispatcher" {
		runDispatcher(ctx, stationops.Dispatcher{
			Commands: commands, Results: results, Targets: targets,
			Writers: stationidentity.NewKubernetesClusterRegistry(management, core, o.writers),
		}, holds)
		return nil
	}
	return runGateway(ctx, o.address, o.publicKeyFile, targets, commands, results, holds, core.CoreV1().ConfigMaps(o.restarts))
}

func runGateway(
	ctx context.Context,
	address, keyPath string,
	targets stationops.KubernetesTargets,
	commands coreclient.ConfigMapInterface,
	results stationops.KubernetesExecutionJournal,
	holds, restarts coreclient.ConfigMapInterface,
) error {
	key, err := submission.LoadPublicKey(keyPath)
	if err != nil {
		return fmt.Errorf("load dedicated station public key: %w", err)
	}
	routes := http.NewServeMux()
	reads := stationops.ReadRoutes{Targets: targets}
	reads.Register(routes)
	stationops.OperationStatus{Reads: reads, Commands: commands, Results: results}.Register(routes)
	journal := stationops.KubernetesJournal{Commands: commands}
	stationops.CommandRoutes{
		Targets: targets, Journal: journal, Holds: stationops.Holds{Records: holds},
		Restarts: stationops.RestartQueue{Commands: journal, Reservations: restarts, Members: targets.Members},
	}.Register(routes)
	server := &http.Server{
		Addr: address, Handler: stationops.NewGateway(key, routes),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second,
	}
	return httpdrain.Serve(ctx, server, 5*time.Second, server.ListenAndServe)
}

// runDispatcher delivers station holds every half second and the command
// journal every two seconds, and sweeps old records every hour, until ctx ends.
// The first two periods count from the start of a round: a slow one must not
// delay the next, or a hold could pass its lease.
func runDispatcher(ctx context.Context, dispatcher stationops.Dispatcher, holds coreclient.ConfigMapInterface) {
	go wait.NonSlidingUntilWithContext(ctx, func(ctx context.Context) {
		cycle, done := context.WithTimeout(ctx, time.Second)
		defer done()
		if err := dispatcher.DeliverHolds(cycle, holds); err != nil && ctx.Err() == nil {
			slog.Warn("station hold store not reconciled", "error", err)
		}
	}, 500*time.Millisecond)
	go wait.UntilWithContext(ctx, func(ctx context.Context) {
		if err := dispatcher.Sweep(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("old station commands not swept", "error", err)
		}
	}, time.Hour)
	wait.NonSlidingUntilWithContext(ctx, func(ctx context.Context) {
		if err := dispatcher.Once(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("station dispatcher could not reconcile command journal", "error", err)
		}
	}, 2*time.Second)
}
