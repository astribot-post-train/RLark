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
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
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

// options are the program's flags.
type options struct {
	managementKubeconfig string
	metricsAddress       string
	probeAddress         string
	// siteNetwork is the SiteNetwork that answers NetworkEnrollments.
	siteNetwork types.NamespacedName
	// The namespaces of the members' kubeconfigs: Station's own, those for node operations, the release's.
	memberCredentials      string
	operationCredentials   string
	releaseCredentials     string
	secretsNamespace       string
	installerBundle        string
	addonsDirectory        string
	stationAPIBootstrapURL string
	stationAPICAFile       string
}

func parseOptions() options {
	var o options
	flag.StringVar(&o.managementKubeconfig, "management-kubeconfig", os.Getenv("KUBECONFIG"),
		"management API kubeconfig; omit to use in-cluster credentials")
	flag.StringVar(&o.memberCredentials, "member-credentials-namespace", "station-system",
		"namespace containing per-member kubeconfig Secrets")
	flag.StringVar(&o.operationCredentials, "node-operation-member-credentials-namespace", "station-operation-member-credentials",
		"namespace containing least-privilege per-member kubeconfigs for node operations")
	flag.StringVar(&o.releaseCredentials, "release-member-credentials-namespace", "rlark-release-member-credentials",
		"namespace of the release's per-member kubeconfigs (rlarkctl release), whose addresses follow the SiteNetwork's names as Station's do")
	flag.StringVar(&o.metricsAddress, "metrics-bind-address", ":8080", "Prometheus metrics bind address")
	flag.StringVar(&o.probeAddress, "health-probe-bind-address", ":8081", "health and readiness probe bind address")
	flag.StringVar(&o.siteNetwork.Namespace, "site-network-namespace", "station-system",
		"namespace of the SiteNetwork that answers NetworkEnrollments")
	flag.StringVar(&o.siteNetwork.Name, "site-network-name", "default", "name of the SiteNetwork that answers NetworkEnrollments")
	flag.StringVar(&o.installerBundle, "installer-bundle", "",
		"the node installer as a tar (bootstrap/build.sh): "+
			"machines of a NodeClass are found on their sites' networks and joined from the list of Machines with it")
	flag.StringVar(&o.addonsDirectory, "addons-dir", "/var/lib/rlark/addons",
		"directory of what the site's addons publish; "+
			"a NodeClass's uplink.setup names a file of a built-in addon (this image carries them) or one in it")
	flag.StringVar(&o.secretsNamespace, "rlark-secrets-namespace", "default",
		"namespace of the management plane where RLark keeps its secrets; a NodeClass names the passwords of its machines there")
	flag.StringVar(&o.stationAPIBootstrapURL, "station-api-bootstrap-url", "",
		"the URL a machine reaches Station API at before it has a tunnel")
	flag.StringVar(&o.stationAPICAFile, "station-api-ca-file", "", "the CA certificate a machine verifies Station API with")
	flag.Parse()
	return o
}

// must ends the program when a step of its start failed.
func must(err error, what string) {
	if err != nil {
		ctrl.Log.Error(err, what)
		os.Exit(1)
	}
}

func main() {
	o := parseOptions()
	ctrl.SetLogger(zap.New(zap.UseDevMode(false)))
	manager := newManager(o)
	addControllers(manager, o)
	addChecks(manager)
	must(manager.Start(ctrl.SetupSignalHandler()), "run Station controller manager")
}

func newManager(o options) ctrl.Manager {
	config, err := clientcmd.BuildConfigFromFlags("", o.managementKubeconfig)
	must(err, "load management Kubernetes credentials")
	// The client's own default, 20 a second, holds up a change of hands of several robots at once by seconds.
	config.QPS, config.Burst = 100, 200
	scheme := runtime.NewScheme()
	utilruntime.Must(corev1.AddToScheme(scheme))
	utilruntime.Must(coordinationv1.AddToScheme(scheme))
	utilruntime.Must(stationv1alpha1.AddToScheme(scheme))
	utilruntime.Must(rlarkv1alpha1.AddToScheme(scheme))
	// RLark's Nodes and Clusters are read as they are now, without keeping all of them in memory.
	uncached := []client.Object{&rlarkv1alpha1.Node{}, &rlarkv1alpha1.Cluster{}}
	manager, err := ctrl.NewManager(config, ctrl.Options{
		Scheme:                  scheme,
		Client:                  client.Options{Cache: &client.CacheOptions{DisableFor: uncached}},
		Metrics:                 metricsserver.Options{BindAddress: o.metricsAddress},
		HealthProbeBindAddress:  o.probeAddress,
		LeaderElection:          true,
		LeaderElectionID:        "station-controller.station.rlark.io",
		LeaderElectionNamespace: "station-system",
	})
	must(err, "create Station controller manager")
	return manager
}

// addControllers registers Station's reconcilers and reporters.
func addControllers(manager ctrl.Manager, o options) {
	reader, writer := manager.GetAPIReader(), manager.GetClient()
	// Every operation and Machine reconcile resolves its cluster: Clusters are read from an informer the watch keeps current.
	registration := controller.ManagementClusterResolver{Reader: manager.GetCache()}
	readiness := controller.ManagementNodeReadiness{Reader: reader}
	access := controller.NodeClassAccess{Reader: reader, Namespace: o.secretsNamespace}

	must((&controller.NodeReconciler{
		Client:    writer,
		Reader:    reader,
		Readiness: readiness,
		Now:       time.Now,
	}).SetupWithManager(manager), "register node reconciler")
	// The Kubernetes version of each member and of its nodes' kubelets, on its RLark Nodes (the console's 集群管理).
	must(manager.Add(&controller.KubernetesVersionReporter{
		Reader:  reader,
		Writer:  writer,
		Members: &controller.MemberClients{Reader: reader, Namespace: o.memberCredentials},
		Every:   time.Minute,
	}), "register Kubernetes version reporter")
	must((&controller.MachineReconciler{
		Client:    writer,
		Reader:    reader,
		Inspector: controller.SSHMachineInspector{Access: access},
		Clusters:  registration,
		Namespace: o.siteNetwork.Namespace,
		Now:       time.Now,
	}).SetupWithManager(manager), "register Machine reconciler")
	must((&controller.NodeOperationReconciler{
		Client:   writer,
		Reader:   reader,
		Clusters: registration,
		Executor: nodeLifecycleExecutor(reader, writer, readiness, access, o),
	}).SetupWithManager(manager), "register node operation reconciler")
	must((&controller.NodeClassReconciler{Client: writer, Reader: reader}).SetupWithManager(manager), "register NodeClass reconciler")
	must((&controller.HeldRobotReconciler{
		Client:   writer,
		Reader:   reader,
		Machines: o.siteNetwork.Namespace,
		Answers:  controller.AnswersSSH,
		Now:      time.Now,
		Digest:   programDigest(),
	}).SetupWithManager(manager), "register held robot reconciler")
	must(manager.Add(&controller.ClockReporter{
		Reader:  reader,
		Writer:  writer,
		Network: o.siteNetwork,
		Measure: controller.MeasureSNTP,
		Synced:  sntp.ClockSynced,
		Now:     time.Now,
	}), "register clock reporter")
	must((&controller.MemberCredentialReconciler{
		Client:     writer,
		Reader:     reader,
		Network:    o.siteNetwork,
		Namespaces: []string{o.memberCredentials, o.releaseCredentials, o.operationCredentials},
	}).SetupWithManager(manager), "register member credential reconciler")
	must(controller.NewNetworkReconciler(writer, reader, o.siteNetwork, time.Now).SetupWithManager(manager), "register SiteNetwork reconciler")
}

// nodeLifecycleExecutor carries out what a NodeOperation asks: joins, removals and changes of hands.
func nodeLifecycleExecutor(
	reader client.Reader, writer client.Client, readiness controller.ManagementNodeReadiness, access controller.NodeClassAccess, o options,
) *controller.NodeLifecycleExecutor {
	members := &controller.MemberClients{Reader: reader, Namespace: o.operationCredentials}
	return &controller.NodeLifecycleExecutor{
		Members:         members,
		ResetDriver:     controller.InClusterNodeReset{Members: members},
		Power:           controller.RobotPowerOff{Members: members, Management: writer, Now: time.Now},
		Management:      writer,
		Reader:          reader,
		Now:             time.Now,
		PeerCleaner:     controller.StationTunnelRelease{Reader: reader, Writer: writer, Members: members, Network: o.siteNetwork},
		JoinedReadiness: controller.StationJoinedReadiness{Reader: reader, Nodes: readiness},
		Installer: &controller.InstallerJoinDriver{
			Reader:     reader,
			Writer:     writer,
			Access:     access,
			Members:    members,
			BundleFile: o.installerBundle,
			AddonsDirs: []string{builtInAddonsDirectory, o.addonsDirectory},
			StationAPI: o.stationAPIBootstrapURL,
			CAFile:     o.stationAPICAFile,
			Now:        time.Now,
		},
	}
}

// addChecks answers the health and readiness probes, and says the level of the documents this build writes, which a
// release compares with its own (apps/rlark/astribot/release/controlplane/station.go).
func addChecks(manager ctrl.Manager) {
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
	must(manager.AddMetricsServerExtraHandler("/document-level", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintln(w, tunneldoc.DocumentLevel)
	})), "register document level")
}
