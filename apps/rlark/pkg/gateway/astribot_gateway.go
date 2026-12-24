package gateway

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/spf13/pflag"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"k8s.io/utils/lru"

	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning/workflow"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationclient"
	"github.com/rlinf/rlark/apps/rlark/astribot/storageconfig"
	"github.com/rlinf/rlark/apps/rlark/astribot/submission"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

// astribotState is what our part of the Gateway holds; Gateway embeds it.
type astribotState struct {
	stationClient    dynamic.Interface
	networkSummary   nodeNetworkSummaryClient
	stationBootstrap workflow.Bootstrap

	// registryHTTPClient browses registries: no proxy, no redirects.
	registryHTTPClient *http.Client

	// vendorCameraClient passes a vendor page's camera offer on to a robot's Orin.
	vendorCameraClient *http.Client

	// registryImages caches image metadata (registryImageInfo) by registry, repository and manifest digest: a
	// digest is a content address, so an entry never goes stale; tags are resolved every time.
	registryImages *lru.Cache

	provisioningWorkflow *workflow.Service
	cameraStreams        cameraStreamLimiter
	cameraMedia          *cameraWHEP

	// submissionKey verifies who a workload was submitted by; without it no assertion is accepted.
	submissionKey ed25519.PublicKey
}

// AstribotConfig is our part of the Gateway's configuration; Config embeds it.
type AstribotConfig struct {
	NetworkObservability bool
	// DisableNativeLogin disables username/password login while retaining JWT and service-account authentication.
	DisableNativeLogin bool
	// SubmissionVerificationKeyPath enables verification of Astribot IAM submitter claims.
	SubmissionVerificationKeyPath string
	CameraMaxLiveStreams          int
	CameraMaxLiveStreamsPerUser   int

	// The fields from here on are required.

	// RegistryBrowseAllowedHosts limits the registry origins the Gateway may query.
	RegistryBrowseAllowedHosts   []string
	StationAPIAddress            string
	StationAPICAFile             string
	StationGatewayCredentialFile string
	// StationAPIBootstrapURL is the HTTPS origin of Station API as a machine
	// that joins reaches it (the api-url station-agent has), for join codes.
	// StationAPIAddress is where the Gateway itself reaches Station API, which
	// may be another address.
	StationAPIBootstrapURL string
}

func defaultAstribotConfig() AstribotConfig {
	return AstribotConfig{CameraMaxLiveStreams: 256, CameraMaxLiveStreamsPerUser: 96}
}

func (c *AstribotConfig) setupFlags(fs *pflag.FlagSet) {
	fs.BoolVar(&c.NetworkObservability, "network-observability", c.NetworkObservability,
		"Expose administrator network observability preview")
	fs.BoolVar(&c.DisableNativeLogin, "disable-native-login", c.DisableNativeLogin,
		"Disable username/password login at /api/v1/auth/login.")
	fs.StringVar(&c.SubmissionVerificationKeyPath, "submission-verification-key", c.SubmissionVerificationKeyPath,
		"Optional Ed25519 public key PEM for Astribot IAM workload submission assertions.")
	fs.IntVar(&c.CameraMaxLiveStreams, "camera-max-live-streams", c.CameraMaxLiveStreams,
		"Maximum concurrent robot camera streams, 0 for unlimited.")
	fs.IntVar(&c.CameraMaxLiveStreamsPerUser, "camera-max-live-streams-per-user", c.CameraMaxLiveStreamsPerUser,
		"Maximum concurrent robot camera streams per user, 0 for unlimited.")
	fs.StringSliceVar(&c.RegistryBrowseAllowedHosts, "registry-browse-allowed-hosts", nil,
		"Exact host[:port] values or IP CIDRs permitted for read-only HTTPS registry browsing")
	fs.StringVar(&c.StationAPIAddress, "station-api-address", "", "Station API HTTPS origin, as the Gateway reaches it")
	fs.StringVar(&c.StationAPICAFile, "station-api-ca-file", "", "Station API CA bundle")
	fs.StringVar(&c.StationGatewayCredentialFile, "station-gateway-credential-file", "",
		"Dedicated Station API network summary credential file")
	fs.StringVar(&c.StationAPIBootstrapURL, "station-api-bootstrap-url", "",
		"Station API HTTPS origin as machines that join reach it")
}

// setupAstribot is NewGateway's part for our state.
func (g *Gateway) setupAstribot() {
	g.registryImages = lru.New(registryImageCacheEntries)
	g.vendorCameraClient = &http.Client{Timeout: 15 * time.Second}
	g.registryHTTPClient = &http.Client{
		Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// initAstribot is init's part for our clients, right after the Kubernetes clients.
func (g *Gateway) initAstribot(ctx context.Context, restConfig *rest.Config) error {
	var err error
	if path := g.config.SubmissionVerificationKeyPath; path != "" {
		if g.submissionKey, err = submission.LoadPublicKey(path); err != nil {
			return fmt.Errorf("load workload submission verification key: %w", err)
		}
	}
	g.cameraMedia, err = newCameraWHEP()
	if err != nil {
		log.FromContext(ctx).Error(err, "Camera WHEP disabled because its configuration is invalid")
	}
	g.stationClient, err = dynamic.NewForConfig(restConfig)
	if err != nil {
		return fmt.Errorf("create dynamic Kubernetes client: %w", err)
	}
	if len(g.config.RegistryBrowseAllowedHosts) == 0 {
		return errors.New("--registry-browse-allowed-hosts is required")
	}
	g.networkSummary, err = stationclient.NewNetworkClient(
		g.config.StationAPIAddress, g.config.StationAPICAFile, g.config.StationGatewayCredentialFile)
	if err != nil {
		return fmt.Errorf("configure Station network summaries: %w", err)
	}
	g.stationBootstrap, err = stationclient.NewBootstrapClient(
		g.config.StationAPIBootstrapURL, g.config.StationAPIAddress, g.config.StationAPICAFile)
	if err != nil {
		return fmt.Errorf("configure join codes: %w", err)
	}
	g.setupProvisioningWorkflow()
	return nil
}

func (g *Gateway) setupProvisioningWorkflow() {
	g.provisioningWorkflow = workflow.New(workflow.Config{
		ManagementNamespace: g.managementNamespace(),
		ServerAddress:       g.config.ServerAddress,
		StationCAFile:       g.config.StationAPICAFile,
	}, g.kubeClient, g.rawClient, g.stationClient, g.stationBootstrap, workflow.Hooks{
		GetKCPAdminCerts:              g.getKCPAdminCerts,
		SignCertViaServer:             g.signCertViaServer,
		StoreProvisionAgentCertSecret: g.storeProvisionAgentCertSecret,
		ImagePullSecretsOf:            g.imagePullSecretsOf,
		ProxyKubeRequest:              g.proxyKubeRequest,
		PublishAddonPackage:           g.publishAddonPackage,
		FetchPodLogs:                  g.fetchPodLogs,
		DistributeJobSecret:           g.distributeJobSecret,
	}, workflow.HTTP{
		RespondError:     respondProvisioningError,
		RespondKubeError: respondKubeError,
		BindJSON:         bindJSON,
		DecodeOneJSON:    decodeOneJSON,
		Actor:            func(c *gin.Context) string { return c.GetString(authSubjectKey) },
		StationNamespace: g.stationNamespace,
	})
}

func respondProvisioningError(c *gin.Context, status int, kind workflow.ErrorKind, message string) {
	code := [...]string{
		workflow.Conflict:       CodeResourceConflict,
		workflow.AlreadyExists:  CodeResourceAlreadyExists,
		workflow.InvalidRequest: CodeInvalidRequest,
		workflow.NotConfigured:  CodeNotConfigured,
	}[kind]
	respondError(c, status, code, message)
}

// startAstribot is Run's part once init is done, before the HTTP server starts.
func (g *Gateway) startAstribot(ctx context.Context) error {
	storageconfig.RerenderClasses(ctx, g.rawClient, g.managementNamespace())
	if err := g.provisioningWorkflow.InterruptProvisions(ctx); err != nil {
		return err
	}
	if err := g.provisioningWorkflow.InterruptNodeJoins(ctx); err != nil {
		return err
	}
	go g.provisioningWorkflow.SweepNodeJoins(ctx)
	go g.robotControlRoutes().SweepClaims(ctx)
	if g.cameraMedia != nil {
		go g.cameraMedia.reconcileStartup(ctx)
	}
	return nil
}

// registerAstribotRoutes registers our routes under api (/api/v1, behind requireJWT), in groups with the
// middleware RegisterRoutes gives the official groups of the same paths.
func (g *Gateway) registerAstribotRoutes(api *gin.RouterGroup) {
	adminAPI := api.Group("", requireAdmin())
	rlinfv1alpha1 := api.Group("/rlinf.io/v1alpha1")
	adminRlinfv1alpha1 := rlinfv1alpha1.Group("", requireAdmin())
	if g.config.NetworkObservability {
		network := adminAPI.Group("/network", boundNetworkQueries)
		network.GET("/overview", g.getNetworkOverview)
		network.GET("/paths", g.getNetworkPaths)
		network.GET("/paths/:id/samples", g.getNetworkSamples)
	}
	adminRlinfv1alpha1.GET("/job-summaries", func(c *gin.Context) { g.listJobs(c, true) })
	jobSecrets := adminAPI.Group("/secrets")
	{
		jobSecrets.GET("", g.listJobSecrets)
		jobSecrets.POST("", g.createJobSecret)
		jobSecrets.PUT("/:name", g.updateJobSecret)
		jobSecrets.DELETE("/:name", g.deleteJobSecret)
	}
	serviceAccounts := adminAPI.Group("/service-accounts")
	{
		serviceAccounts.GET("", g.listServiceAccounts)
		serviceAccounts.POST("", g.createServiceAccount)
		serviceAccounts.POST("/:name/token", g.rotateServiceAccountToken)
		serviceAccounts.DELETE("/:name", g.deleteServiceAccount)
	}
	g.registerStationRoutes(adminAPI)
	g.registerJoinRoutes(adminAPI)
	api.GET("/node-networks/:name", g.handleNodeNetwork)
	api.POST("/vendor-pages/:address/offer", requireOperator(), g.handleVendorCameraOffer)
	// Any signed-in account: the robots' addresses and public keys are what a machine needs to know them by, and
	// logging in still takes a key on the SSH key page. A machine people share refreshes its ssh_config with a
	// service account of role user, not with someone's operator login (astribot/s1u/robot_ssh.sh --refresh).
	api.GET("/robot-ssh", g.handleRobotSSH)
	api.GET("/site-nodes", g.handleListSiteNodes)
	api.GET("/site-nodes/:name", g.handleGetSiteNode)

	adminClusters := adminAPI.Group("/clusters")
	{
		adminClusters.PUT("/:cluster_id/node-agents", g.setClusterNodeAgents)
		adminClusters.PUT("/:cluster_id/display-name", g.setClusterDisplayName)
		adminClusters.PUT("/:cluster_id/cluster-type", g.setClusterType)
		adminClusters.PUT("/:cluster_id/location", g.setClusterLocation)
	}

	g.registerRobotRoutes(rlinfv1alpha1.Group("/nodes"))
	g.robotsRoutes().Register(rlinfv1alpha1.Group("/robots"), requireOperator())
	adminNodes := adminRlinfv1alpha1.Group("/nodes")
	{
		adminNodes.PUT("/:name/display-name", g.handleSetNodeDisplayName)
	}

	imageRegistries := adminAPI.Group("/image-registries")
	{
		imageRegistries.GET("/:id/repositories", g.handleRegistryRepositories)
		imageRegistries.GET("/:id/tags", g.handleRegistryTags)
		imageRegistries.GET("/:id/tag-details", g.handleRegistryTagDetails)
		imageRegistries.GET("/:id/manifest", g.handleRegistryManifest)
	}
	api.GET("/image-registries/:id/password", g.auditRegistryPasswordAccess(), requireAdmin(), g.handleGetImageRegistryPassword)
}

// registerStationRoutes registers the administrator's routes of the site nodes and their networks.
func (g *Gateway) registerStationRoutes(adminAPI *gin.RouterGroup) {
	station := adminAPI.Group("/station/stations")
	{
		station.GET("", g.handleListStations)
		station.GET("/:name", g.handleGetStation)
		g.stationObservation().Register(station)
		station.GET("/:name/body-state", g.handleStationBodyState)
		station.DELETE("/:name", g.handleDeleteStation)
		station.DELETE("/:name/conflict", g.handleForgetConflictingStation)
	}
	adminAPI.GET("/station/summary", g.handleStationSummary)
	adminAPI.GET("/station/node-events", g.handleNodeEvents)
	stationNodeOperations := adminAPI.Group("/station/node-operations")
	{
		stationNodeOperations.POST("", g.handleCreateNodeOperation)
		stationNodeOperations.GET("", g.handleListNodeOperations)
		stationNodeOperations.GET("/:name", g.handleGetNodeOperation)
	}
	adminAPI.GET("/station/site-network", g.handleGetSiteNetwork)
	adminAPI.GET("/station/site-network/spec", g.handleGetSiteNetworkSpec)
	adminAPI.PUT("/station/site-network/spec", g.handleUpdateSiteNetworkSpec)
	adminAPI.PUT("/station/site-network/sites/:site/discovery", g.handleUpdateSiteDiscovery)
	adminAPI.GET("/station/site-network/sites/:site/scan", g.handleGetDiscoveryScan)
	adminAPI.POST("/station/site-network/sites/:site/scan", g.handleStartDiscoveryScan)
	g.registerRobotModelRoutes(adminAPI)
}

// registerJoinRoutes registers the administrator's routes by which machines become nodes and clusters are provisioned.
func (g *Gateway) registerJoinRoutes(adminAPI *gin.RouterGroup) {
	nodeAdmissions := adminAPI.Group("/station/node-admissions")
	{
		nodeAdmissions.GET("", g.handleListNodeAdmissions)
		nodeAdmissions.POST("", g.handleIssueNodeAdmission)
		nodeAdmissions.POST("/:name/reissue", g.handleReissueNodeAdmission)
		nodeAdmissions.POST("/:name/revoke", g.handleRevokeNodeAdmission)
	}
	nodeJoins := adminAPI.Group("/station/node-joins")
	{
		nodeJoins.GET("", g.provisioningWorkflow.HandleListNodeJoins)
		nodeJoins.POST("", g.provisioningWorkflow.HandleCreateNodeJoin)
		nodeJoins.GET("/:name", g.provisioningWorkflow.HandleGetNodeJoin)
		nodeJoins.POST("/:name/retry", g.provisioningWorkflow.HandleRetryNodeJoin)
		nodeJoins.POST("/:name/clear", g.provisioningWorkflow.HandleClearNodeJoin)
	}
	adminAPI.GET("/station/machines", g.handleListMachines)
	adminAPI.POST("/station/machines/:name/rejoin", g.handleRejoinMachine)
	adminAPI.DELETE("/station/machines/:name", g.handleForgetMachine)
	adminAPI.POST("/station/machines/:name/withdraw", g.handleWithdrawMachineJoin)
	adminAPI.POST("/station/machines/admit", g.handleAdmitMachines)
	adminAPI.GET("/station/node-classes/:name/access", g.handleGetNodeClassAccess)
	adminAPI.PUT("/station/node-classes/:name/access", g.handleSetNodeClassAccess)
	adminAPI.PUT("/station/node-classes/:name/naming", g.handleSetNodeClassNaming)
	clusterProvisions := adminAPI.Group("/cluster-provisions")
	{
		clusterProvisions.GET("", g.provisioningWorkflow.HandleListClusterProvisions)
		clusterProvisions.POST("", g.provisioningWorkflow.HandleCreateClusterProvision)
		clusterProvisions.GET("/:name", g.provisioningWorkflow.HandleGetClusterProvision)
		clusterProvisions.POST("/:name/retry", g.provisioningWorkflow.HandleRetryClusterProvision)
		clusterProvisions.POST("/:name/code", g.provisioningWorkflow.HandleClusterProvisionCode)
		clusterProvisions.POST("/:name/clear", g.provisioningWorkflow.HandleClearClusterProvision)
	}
}
