package nodeimage

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"time"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/httpdrain"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// brokerMember is one inventory entry and the client that verifies its executors.
type brokerMember struct {
	brokerMemberConfig
	client kubernetes.Interface
}

// Serve runs the broker of a configured member inventory on an internal TLS
// listener. It never uses the release kubeconfig implicitly and cannot enroll a
// member using data received over HTTP.
func Serve(ctx context.Context, configFile string) error {
	config, err := loadBrokerConfig(configFile)
	if err != nil {
		return err
	}
	mgmtConfig, err := loadBrokerKubeconfig(config.Management)
	if err != nil {
		return fmt.Errorf("load node image broker management identity: %w", err)
	}
	handler, err := newBroker(config, mgmtConfig)
	if err != nil {
		return err
	}
	server := &http.Server{
		Addr: config.Listen, Handler: handler, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second,
		TLSConfig:   &tls.Config{MinVersion: tls.VersionTLS12},
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	return httpdrain.Serve(ctx, server, 5*time.Second, func() error { return server.ListenAndServeTLS(config.TLSCert, config.TLSKey) })
}

func newBroker(config brokerServerConfig, mgmtConfig *rest.Config) (broker, error) {
	scheme := runtime.NewScheme()
	if err := rlark.AddToScheme(scheme); err != nil {
		return broker{}, err
	}
	management, err := client.New(mgmtConfig, client.Options{Scheme: scheme})
	if err != nil {
		return broker{}, err
	}
	members := make(map[string]brokerMember, len(config.Members))
	for name, member := range config.Members {
		conf, err := loadBrokerKubeconfig(member.Kubeconfig)
		if err != nil {
			return broker{}, fmt.Errorf("load verifier identity for %s: %w", name, err)
		}
		memberClient, err := kubernetes.NewForConfig(conf)
		if err != nil {
			return broker{}, err
		}
		members[name] = brokerMember{brokerMemberConfig: member, client: memberClient}
	}
	served := broker{management: management, members: members}
	if config.AutoIssueBatchGrants {
		if served.authorizer, err = kubernetes.NewForConfig(mgmtConfig); err != nil {
			return broker{}, err
		}
	}
	return served, nil
}
