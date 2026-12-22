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

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationops"
	"github.com/rlinf/rlark/apps/rlark/astribot/submission"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/tools/clientcmd"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx); err != nil {
		slog.Error("station operator stopped", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	mode := flag.String("mode", "", "gateway or dispatcher")
	address := flag.String("addr", ":8094", "private station gateway listen address")
	kubeconfig := flag.String("kubeconfig", "", "dedicated management Kubernetes credential")
	readNamespace := flag.String("read-credentials", "station-operator-reader-credentials", "member kubeconfig reader namespace")
	writeNamespace := flag.String("write-credentials", "station-operator-writer-credentials", "member kubeconfig intent writer namespace")
	commandNamespace := flag.String("commands", "station-operator-commands", "immutable station commands namespace")
	resultNamespace := flag.String("results", "station-operator-results", "device delivery receipt namespace")
	restartNamespace := flag.String("restarts", "station-operator-restarts", "per-Node restart reservations namespace")
	holdNamespace := flag.String("holds", "station-operator-holds", "station hold lease namespace")
	keyPath := flag.String("public-key", "", "station IAM Ed25519 public verification key")
	flag.Parse()
	if *kubeconfig == "" || (*mode != "gateway" && *mode != "dispatcher") {
		return errors.New("explicit kubeconfig and gateway or dispatcher mode are required")
	}
	stores := map[string]struct{}{}
	for _, namespace := range []string{*readNamespace, *writeNamespace, *commandNamespace, *resultNamespace, *holdNamespace, *restartNamespace} {
		if _, exists := stores[namespace]; exists || namespace == "" {
			return errors.New("the command, result, restart, hold, reader and writer stores require distinct namespaces")
		}
		stores[namespace] = struct{}{}
	}
	config, err := clientcmd.BuildConfigFromFlags("", *kubeconfig)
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
	reader := stationidentity.NewKubernetesClusterRegistry(management, core, *readNamespace)
	targets := stationops.KubernetesTargets{
		Management: management, Members: reader, Scope: core.CoreV1().ConfigMaps(stationops.ScopeNamespace),
	}
	commands := core.CoreV1().ConfigMaps(*commandNamespace)
	holds := core.CoreV1().ConfigMaps(*holdNamespace)
	results := stationops.KubernetesExecutionJournal{Results: core.CoreV1().ConfigMaps(*resultNamespace)}
	if *mode == "dispatcher" {
		runDispatcher(ctx, stationops.Dispatcher{
			Commands: commands, Results: results, Targets: targets,
			Writers: stationidentity.NewKubernetesClusterRegistry(management, core, *writeNamespace),
		}, holds)
		return nil
	}
	return runGateway(ctx, *address, *keyPath, targets, commands, results, holds, core.CoreV1().ConfigMaps(*restartNamespace))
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
	server := http.Server{
		Addr: address, Handler: stationops.NewGateway(key, routes),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second,
	}
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		<-ctx.Done()
		shutdown, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		_ = server.Shutdown(shutdown)
	}()
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	// ListenAndServe returns as soon as Shutdown starts; requests in flight have until it ends.
	<-drained
	return nil
}

// runDispatcher delivers station holds every half second and the command
// journal every two seconds, and sweeps old records every hour, until ctx ends.
func runDispatcher(ctx context.Context, dispatcher stationops.Dispatcher, holds coreclient.ConfigMapInterface) {
	go func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			cycle, done := context.WithTimeout(ctx, time.Second)
			err := dispatcher.DeliverHolds(cycle, holds)
			done()
			if err != nil && ctx.Err() == nil {
				slog.Warn("station hold store not reconciled", "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	go wait.UntilWithContext(ctx, func(ctx context.Context) {
		if err := dispatcher.Sweep(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("old station commands not swept", "error", err)
		}
	}, time.Hour)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		if err := dispatcher.Once(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("station dispatcher could not reconcile command journal", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
