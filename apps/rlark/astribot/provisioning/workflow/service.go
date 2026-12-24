// Package workflow owns Astribot's staged node admission and cluster provisioning.
package workflow

import (
	"context"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/api/kubeclients/clientset/versioned"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeadmission"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/registry"
	"github.com/rlinf/rlark/apps/rlark/pkg/addons"
	"golang.org/x/crypto/ssh"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

// Bootstrap is the verified Station API used to obtain installer artifacts.
type Bootstrap interface {
	nodeadmission.Bootstrap
	Open(ctx context.Context, path string) (io.ReadCloser, int64, error)
	BundleDigest(ctx context.Context) (string, error)
}

// Hooks are the cross-feature infrastructure needed by the provisioning stages.
type Hooks struct {
	GetKCPAdminCerts              func() (certPEM, keyPEM, caPEM []byte, err error)
	SignCertViaServer             func(agentID string) (certPEM, keyPEM string, err error)
	StoreProvisionAgentCertSecret func(ctx context.Context, agentID string, caPEM, certPEM, keyPEM []byte, provisionUID types.UID) error
	ImagePullSecretsOf            func(ctx context.Context, agentID string) ([]registry.ImagePullSecret, error)
	ProxyKubeRequest              func(ctx context.Context, method, agentID, path string, body []byte) (*http.Response, error)
	PublishAddonPackage           func(ctx context.Context, cluster, addon, version string) (addons.ItemMeta, int, error)
	FetchPodLogs                  func(ctx context.Context, agentID, podNamespace, podName string) (string, error)
	DistributeJobSecret           func(ctx context.Context, secret, cluster string) error
}

// HTTP keeps the Gateway's existing API envelopes, actor identity and cluster namespace mapping. BindJSON, DecodeOneJSON
// and StationNamespace have answered the request when they fail.
type HTTP struct {
	RespondError     func(c *gin.Context, status int, kind ErrorKind, message string)
	RespondKubeError func(c *gin.Context, message string, err error)
	BindJSON         func(c *gin.Context, into any) bool
	DecodeOneJSON    func(c *gin.Context, limit int64, into any, emptyAllowed bool) bool
	Actor            func(c *gin.Context) string
	StationNamespace func(c *gin.Context, clusterID string) (string, error)
}

type Config struct {
	ManagementNamespace string
	ServerAddress       string
	StationCAFile       string
}

// Service owns the in-process run registries and carries the clients for both workflows.
type Service struct {
	kubeClient       versioned.Interface
	rawClient        kubernetes.Interface
	stationClient    dynamic.Interface
	stationBootstrap Bootstrap
	namespace        string
	serverAddress    string
	stationCAFile    string
	// provisionDial logs in with the login's password, and answers the host key shown.
	provisionDial func(context.Context, provisioning.Login) (provisioning.Machine, string, error)
	// keyDial logs in as root with RLark's login key.
	keyDial func(context.Context, provisioning.Login, ssh.Signer) (provisioning.Machine, error)
	// apiDial opens a connection to a cluster's API at host:port, and closes it.
	apiDial func(ctx context.Context, address string) error
	// waitStep is how often a stage that waits looks again; now is the clock the wait for a tunnel judges by.
	waitStep   time.Duration
	now        func() time.Time
	hooks      Hooks
	http       HTTP
	provisions stagedRuns
	// declaring is held while a making chooses its networks.
	declaring sync.Mutex
	nodeJoins stagedRuns
}

func New(
	config Config, client versioned.Interface, raw kubernetes.Interface, station dynamic.Interface,
	bootstrap Bootstrap, hooks Hooks, httpTools HTTP,
) *Service {
	return &Service{
		kubeClient: client, rawClient: raw, stationClient: station, stationBootstrap: bootstrap,
		namespace: config.ManagementNamespace, serverAddress: config.ServerAddress, stationCAFile: config.StationCAFile,
		provisionDial: provisioning.DialMachine, keyDial: provisioning.DialMachineKey, apiDial: dialAPI,
		waitStep: 5 * time.Second, now: time.Now, hooks: hooks, http: httpTools,
	}
}
