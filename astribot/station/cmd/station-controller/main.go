package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/controller"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/sntp"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/tools/clientcmd"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

// builtInAddonsDirectory is where this program's image holds the built-in addons (apps/rlark/pkg/addons/catalog).
const builtInAddonsDirectory = "/usr/share/rlark/addons"

// programDigest is the sha256 of this program's file.
func programDigest() string {
	path, err := os.Executable()
	utilruntime.Must(err)
	data, err := os.ReadFile(path)
	utilruntime.Must(err)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func main() {
	var kubeconfig, credentialsNamespace, nodeOperationCredentialsNamespace, releaseCredentialsNamespace, metricsAddress, probeAddress, networkNamespace, networkName string
	var installerBundle, addonsDirectory, stationAPIBootstrapURL, stationAPICAFile, secretsNamespace string
	flag.StringVar(&kubeconfig, "management-kubeconfig", os.Getenv("KUBECONFIG"), "management API kubeconfig; omit to use in-cluster credentials")
	flag.StringVar(&credentialsNamespace, "member-credentials-namespace", "station-system", "namespace containing per-member kubeconfig Secrets")
	flag.StringVar(&nodeOperationCredentialsNamespace, "node-operation-member-credentials-namespace", "station-operation-member-credentials", "namespace containing least-privilege per-member kubeconfigs for node operations")
	flag.StringVar(&releaseCredentialsNamespace, "release-member-credentials-namespace", "rlark-release-member-credentials", "namespace of the release's per-member kubeconfigs (rlarkctl release), whose addresses follow the SiteNetwork's names as Station's do")
	flag.StringVar(&metricsAddress, "metrics-bind-address", ":8080", "Prometheus metrics bind address")
	flag.StringVar(&probeAddress, "health-probe-bind-address", ":8081", "health and readiness probe bind address")
	flag.StringVar(&networkNamespace, "site-network-namespace", "station-system", "namespace of the SiteNetwork that answers NetworkEnrollments")
	flag.StringVar(&networkName, "site-network-name", "default", "name of the SiteNetwork that answers NetworkEnrollments")
	flag.StringVar(&installerBundle, "installer-bundle", "", "the node installer as a tar (bootstrap/build.sh): machines of a NodeClass are found on their sites' networks and joined from the list of Machines with it")
	flag.StringVar(&addonsDirectory, "addons-dir", "/var/lib/rlark/addons", "directory of what the site's addons publish; a NodeClass's uplink.setup names a file of a built-in addon (this image carries them) or one in it")
	flag.StringVar(&secretsNamespace, "rlark-secrets-namespace", "default", "namespace of the management plane where RLark keeps its secrets; a NodeClass names the passwords of its machines there")
	flag.StringVar(&stationAPIBootstrapURL, "station-api-bootstrap-url", "", "the URL a machine reaches Station API at before it has a tunnel")
	flag.StringVar(&stationAPICAFile, "station-api-ca-file", "", "the CA certificate a machine verifies Station API with")
	flag.Parse()
	ctrl.SetLogger(zap.New(zap.UseDevMode(false)))
	must := func(err error, what string) {
		if err != nil {
			ctrl.Log.Error(err, what)
			os.Exit(1)
		}
	}

	config, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	must(err, "load management Kubernetes credentials")
	// The client's own default, 20 a second, holds up a change of hands of several robots at once by seconds.
	config.QPS, config.Burst = 100, 200
	scheme := runtime.NewScheme()
	utilruntime.Must(corev1.AddToScheme(scheme))
	utilruntime.Must(coordinationv1.AddToScheme(scheme))
	utilruntime.Must(stationv1alpha1.AddToScheme(scheme))
	utilruntime.Must(rlarkv1alpha1.AddToScheme(scheme))
	manager, err := ctrl.NewManager(config, ctrl.Options{
		Scheme: scheme,
		// RLark's Nodes and Clusters are read as they are now, without keeping all of them in memory.
		Client:                  client.Options{Cache: &client.CacheOptions{DisableFor: []client.Object{&rlarkv1alpha1.Node{}, &rlarkv1alpha1.Cluster{}}}},
		Metrics:                 metricsserver.Options{BindAddress: metricsAddress},
		HealthProbeBindAddress:  probeAddress,
		LeaderElection:          true,
		LeaderElectionID:        "station-controller.station.rlark.io",
		LeaderElectionNamespace: "station-system",
	})
	must(err, "create Station controller manager")
	reader, writer := manager.GetAPIReader(), manager.GetClient()
	network := types.NamespacedName{Namespace: networkNamespace, Name: networkName}
	// Every operation and Machine reconcile resolves its cluster: Clusters are read from an informer the watch keeps current.
	registration := controller.ManagementClusterResolver{Reader: manager.GetCache()}
	readiness := controller.ManagementNodeReadiness{Reader: reader}
	targetReader := controller.NewKubeconfigNodeReader(controller.SecretKubeconfigSource{Reader: reader, Namespace: credentialsNamespace})
	must(controller.NewNodeReconciler(writer, reader, readiness, controller.DefaultOfflineAfter, time.Now).SetupWithManager(manager), "register node reconciler")
	// The Kubernetes version of each member and of its nodes' kubelets, on its RLark Nodes (the console's 集群管理).
	must(manager.Add(&controller.KubernetesVersionReporter{Reader: reader, Writer: writer, Members: targetReader, Every: time.Minute}), "register Kubernetes version reporter")
	memberCredentialNamespaces := []string{credentialsNamespace, releaseCredentialsNamespace, nodeOperationCredentialsNamespace}
	members := controller.NewKubeconfigNodeReader(controller.SecretKubeconfigSource{Reader: reader, Namespace: nodeOperationCredentialsNamespace})
	access := controller.NodeClassAccess{Reader: reader, Namespace: secretsNamespace}
	peerCleaner := controller.StationTunnelRelease{Reader: reader, Writer: writer, Members: members, Network: network}
	executor := &controller.NodeLifecycleExecutor{
		Members:         members,
		ResetDriver:     controller.InClusterNodeReset{Members: members},
		Power:           controller.RobotPowerOff{Members: members, Management: writer, Now: time.Now},
		Management:      writer,
		PeerCleaner:     peerCleaner,
		JoinedReadiness: controller.StationJoinedReadiness{Reader: reader, Nodes: readiness},
		Installer: &controller.InstallerJoinDriver{Reader: reader, Writer: writer, Access: access, Members: members,
			BundleFile: installerBundle, AddonsDirs: []string{builtInAddonsDirectory, addonsDirectory}, StationAPI: stationAPIBootstrapURL, CAFile: stationAPICAFile, Now: time.Now},
	}
	operations := controller.NewNodeOperationReconciler(writer, reader, registration, executor)
	// Every robot of a site changes hands at once (a whole site is asked together): each operation is its own machine.
	operations.Concurrency = 128
	must((&controller.MachineReconciler{Client: writer, Reader: reader, Inspector: controller.SSHMachineInspector{Access: access},
		Clusters: registration, Namespace: networkNamespace, Now: time.Now}).SetupWithManager(manager), "register Machine reconciler")
	must(operations.SetupWithManager(manager), "register node operation reconciler")
	must((&controller.NodeClassReconciler{Client: writer, Reader: reader}).SetupWithManager(manager), "register NodeClass reconciler")
	must((&controller.HeldRobotReconciler{Client: writer, Reader: reader, Machines: networkNamespace, Answers: controller.AnswersSSH, Now: time.Now, Digest: programDigest()}).SetupWithManager(manager), "register held robot reconciler")
	must(manager.Add(&controller.ClockReporter{Reader: reader, Writer: writer, Network: network, Measure: controller.MeasureSNTP, Synced: sntp.ClockSynced, Now: time.Now}), "register clock reporter")
	networkReconciler := controller.NewNetworkReconciler(writer, reader, network, time.Now)
	networkReconciler.MemberCredentialNamespaces = memberCredentialNamespaces
	must(networkReconciler.SetupWithManager(manager), "register SiteNetwork reconciler")
	must(manager.AddHealthzCheck("healthz", healthz.Ping), "register health check")
	must(manager.AddReadyzCheck("readyz", healthz.Ping), "register readiness check")
	must(manager.AddReadyzCheck("cache-sync", func(request *http.Request) error {
		ctx, cancel := context.WithTimeout(request.Context(), 2*time.Second)
		defer cancel()
		if !manager.GetCache().WaitForCacheSync(ctx) {
			return errors.New("controller caches are not synchronized")
		}
		return nil
	}), "register cache readiness check")
	must(manager.Start(ctrl.SetupSignalHandler()), "run Station controller manager")
}
