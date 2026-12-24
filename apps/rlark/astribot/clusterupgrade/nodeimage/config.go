package nodeimage

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/yaml"
)

// BrokerConfigEnv names the broker's configuration file. A process that has it
// serves the broker instead of an upgrade.
const BrokerConfigEnv = "RLARK_NODE_IMAGE_BROKER_CONFIG"

type brokerMemberConfig struct {
	ClusterUID    types.UID `json:"clusterUID"`
	Kubeconfig    string    `json:"kubeconfig"`
	ExecutorImage string    `json:"executorImage"`
}

type brokerServerConfig struct {
	Listen     string                        `json:"listen"`
	TLSCert    string                        `json:"tlsCert"`
	TLSKey     string                        `json:"tlsKey"`
	Management string                        `json:"managementKubeconfig"`
	Members    map[string]brokerMemberConfig `json:"members"`
}

func loadBrokerConfig(path string) (brokerServerConfig, error) {
	var config brokerServerConfig
	data, err := os.ReadFile(path)
	if err != nil {
		return config, err
	}
	if yaml.UnmarshalStrict(data, &config) != nil {
		return config, errors.New("invalid node image broker configuration")
	}
	// Without a host, or with an unspecified one, the broker would answer on every network of its machine.
	host, _, _ := net.SplitHostPort(config.Listen)
	if host == "" || net.ParseIP(host).IsUnspecified() {
		return config, errors.New("node image broker requires an explicit listen address")
	}
	for name, member := range config.Members {
		if member.ClusterUID == "" || clusterupgrade.ValidatePinnedImage(member.ExecutorImage) != nil {
			return config, fmt.Errorf("member %s requires its Cluster UID and a digest-pinned approved executor", name)
		}
	}
	return config, nil
}

func loadBrokerKubeconfig(path string) (*rest.Config, error) {
	if path == "" {
		// The loader would take the identity of the broker's own Pod.
		return nil, errors.New("a kubeconfig is required")
	}
	config, err := clientcmd.BuildConfigFromFlags("", path)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(config.Host, "https://") || config.Insecure {
		return nil, errors.New("broker kubeconfig must use verified HTTPS")
	}
	return config, nil
}
