package nodeimage

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"slices"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// BrokerConfigEnv names the broker's configuration file. A process that has it
// serves the broker instead of an upgrade.
const BrokerConfigEnv = "RLARK_NODE_IMAGE_BROKER_CONFIG"

type brokerMemberConfig struct {
	ClusterUID    types.UID `json:"clusterUID"`
	Kubeconfig    string    `json:"kubeconfig"`
	ExecutorImage string    `json:"executorImage,omitempty"`
}

type brokerServerConfig struct {
	AutoIssueBatchGrants bool                          `json:"autoIssueBatchGrants,omitempty"`
	Listen               string                        `json:"listen"`
	TLSCert              string                        `json:"tlsCert"`
	TLSKey               string                        `json:"tlsKey"`
	Management           string                        `json:"managementKubeconfig"`
	Members              map[string]brokerMemberConfig `json:"members"`
}

// loadBrokerConfig validates the operator-provided broker configuration once.
func loadBrokerConfig(path string) (brokerServerConfig, error) {
	var config brokerServerConfig
	file, err := os.Open(path)
	if err != nil {
		return config, err
	}
	defer func() { _ = file.Close() }()
	decoder := json.NewDecoder(io.LimitReader(file, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil || decoder.Decode(new(any)) != io.EOF {
		return config, errors.New("invalid node image broker configuration")
	}
	if slices.Contains([]string{config.Management, config.Listen, config.TLSCert, config.TLSKey}, "") || len(config.Members) == 0 {
		return config, errors.New("node image broker requires TLS, management identity and an explicit member inventory")
	}
	host, _, err := net.SplitHostPort(config.Listen)
	if err != nil || host == "" || host == "0.0.0.0" || host == "::" {
		return config, errors.New("node image broker requires an explicit listen address")
	}
	for name, member := range config.Members {
		if member.ClusterUID == "" || member.Kubeconfig == "" {
			return config, fmt.Errorf("member %s requires an identity and verification kubeconfig", name)
		}
		if config.AutoIssueBatchGrants && clusterupgrade.ValidatePinnedImage(member.ExecutorImage) != nil {
			return config, fmt.Errorf("member %s requires a digest-pinned approved executor for batch grants", name)
		}
	}
	return config, nil
}

func loadBrokerKubeconfig(path string) (*rest.Config, error) {
	config, err := clientcmd.BuildConfigFromFlags("", path)
	if err != nil {
		return nil, err
	}
	server, err := url.Parse(config.Host)
	if err != nil || server.Scheme != "https" || server.Hostname() == "" || config.Insecure {
		return nil, errors.New("broker kubeconfig must use verified HTTPS")
	}
	return config, nil
}
