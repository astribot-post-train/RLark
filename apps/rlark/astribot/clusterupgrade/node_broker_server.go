package clusterupgrade

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type brokerMember struct {
	brokerMemberConfig
	client kubernetes.Interface
}

// ServeNodeImageBroker loads a trusted explicit member inventory and runs the
// broker on an internal TLS listener. It never uses the release kubeconfig
// implicitly and cannot enroll a member using data received over HTTP.
func ServeNodeImageBroker(ctx context.Context, configFile string) error {
	config, err := loadBrokerConfig(configFile)
	if err != nil {
		return err
	}
	mgmtConfig, err := loadBrokerKubeconfig(config.Management)
	if err != nil {
		return fmt.Errorf("load node image broker management identity: %w", err)
	}
	broker, err := newNodeImageBroker(config, mgmtConfig)
	if err != nil {
		return err
	}
	server := &http.Server{
		Addr: config.Listen, Handler: broker, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second,
		TLSConfig:   &tls.Config{MinVersion: tls.VersionTLS12},
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	stopped := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(stopped)
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	})
	defer stop()
	err = server.ListenAndServeTLS(config.TLSCert, config.TLSKey)
	if errors.Is(err, http.ErrServerClosed) {
		<-stopped
		return nil
	}
	return err
}

// newNodeImageBroker binds the management client and the explicit member
// inventory; batch grants are issued only when the operator enables them.
func newNodeImageBroker(config brokerServerConfig, mgmtConfig *rest.Config) (NodeImageBroker, error) {
	scheme := runtime.NewScheme()
	if err := rlark.AddToScheme(scheme); err != nil {
		return NodeImageBroker{}, err
	}
	management, err := client.New(mgmtConfig, client.Options{Scheme: scheme})
	if err != nil {
		return NodeImageBroker{}, err
	}
	members := make(map[string]brokerMember, len(config.Members))
	for name, member := range config.Members {
		conf, err := loadBrokerKubeconfig(member.Kubeconfig)
		if err != nil {
			return NodeImageBroker{}, fmt.Errorf("load verifier identity for %s: %w", name, err)
		}
		memberClient, err := kubernetes.NewForConfig(conf)
		if err != nil {
			return NodeImageBroker{}, err
		}
		members[name] = brokerMember{brokerMemberConfig: member, client: memberClient}
	}
	broker := NodeImageBroker{
		Management: management,
		Member: func(_ context.Context, name string, uid types.UID) (kubernetes.Interface, error) {
			member, found := members[name]
			if !found || uid != member.ClusterUID {
				return nil, ErrNodeImageGrant
			}
			return member.client, nil
		},
	}
	if config.AutoIssueBatchGrants {
		authorizer, err := kubernetes.NewForConfig(mgmtConfig)
		if err != nil {
			return NodeImageBroker{}, err
		}
		broker.Issuer = &BatchGrantIssuer{
			Management: management,
			CheckControllerOwnership: func(ctx context.Context, namespace, child, parent string) error {
				return verifyBatchWriters(ctx, authorizer, namespace, child, parent)
			},
			ApprovedExecutor: func(name string, uid types.UID) (string, bool) {
				member, ok := members[name]
				return member.ExecutorImage, ok && member.ClusterUID == uid
			},
		}
	}
	return broker, nil
}
