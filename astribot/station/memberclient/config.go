package memberclient

import (
	"errors"
	"net/url"
	"time"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// RESTConfig validates inline member credentials and bounds each API request. What a kubeconfig that does not parse
// says is left out: the error may quote the credential.
func RESTConfig(kubeconfig []byte, timeout time.Duration) (*rest.Config, error) {
	config, err := clientcmd.RESTConfigFromKubeConfig(kubeconfig)
	if err != nil {
		return nil, errors.New("invalid member kubeconfig")
	}
	serverURL, err := url.Parse(config.Host)
	if err != nil || serverURL.Scheme != "https" || serverURL.Host == "" {
		return nil, errors.New("member API server must use HTTPS")
	}
	if config.TLSClientConfig.Insecure || config.ExecProvider != nil || config.AuthProvider != nil {
		return nil, errors.New("insecure TLS and external credential plugins are unsupported")
	}
	if config.TLSClientConfig.CAFile != "" || config.TLSClientConfig.CertFile != "" || config.TLSClientConfig.KeyFile != "" {
		return nil, errors.New("file-path TLS credentials are unsupported; embed data in the management Secret")
	}
	config.Timeout = timeout
	config.QPS, config.Burst = 200, 400
	return config, nil
}
