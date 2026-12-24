package component

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/client-go/transport/spdy"

	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/rlarkadm/constants"
)

// issueKCPIdentities gives the control plane's components their identities in kcp and writes each
// credential into the Secret its Pods mount. kcp's administrator credential is used for this
// only: kcp writes it anew at every start, so a component given it would be turned away after kcp's
// first restart.
func issueKCPIdentities(ctx context.Context, clientset kubernetes.Interface, kubeconfig string) error {
	kcpConfig, server, stop, err := connectKCPAdmin(ctx, clientset, kubeconfig)
	if err != nil {
		return err
	}
	defer close(stop)
	kcp, err := kubernetes.NewForConfig(kcpConfig)
	if err != nil {
		return err
	}
	store := identity.Secrets{Client: clientset, Namespace: constants.Namespace}
	for _, c := range identity.RLark() {
		cred, err := identity.Issue(ctx, kcp, c, server, kcpConfig.CAData)
		if err != nil {
			return fmt.Errorf("identity of %s: %w", c.Name, err)
		}
		if err := store.Put(ctx, c, cred); err != nil {
			return err
		}
		log.GetLogger().Info("kcp identity issued", "component", c.Name, "token", cred.Secret, "in", store.Where(c))
	}
	return nil
}

// connectKCPAdmin reaches kcp as its administrator through a port forward to its Pod, open until stop is closed. server
// is where the components reach kcp: where the administrator's kubeconfig says. The certificate is checked for that name.
func connectKCPAdmin(ctx context.Context, clientset kubernetes.Interface, kubeconfig string) (config *rest.Config, server string, stop chan struct{}, err error) {
	pods, err := clientset.CoreV1().Pods(constants.Namespace).List(ctx, metav1.ListOptions{
		LabelSelector: "app=" + constants.ComponentKCP,
	})
	if err != nil {
		return nil, "", nil, fmt.Errorf("list kcp pods: %w", err)
	}
	if len(pods.Items) == 0 {
		return nil, "", nil, fmt.Errorf("no kcp pods found")
	}
	podName := pods.Items[0].Name
	if config, err = kcpAdminConfig(ctx, kubeconfig, podName); err != nil {
		return nil, "", nil, err
	}
	server = config.Host
	address, err := url.Parse(server)
	if err != nil {
		return nil, "", nil, err
	}
	member, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	if err != nil {
		return nil, "", nil, fmt.Errorf("build kubeconfig: %w", err)
	}
	local, stop, err := forwardKCP(member, clientset, podName)
	if err != nil {
		return nil, "", nil, err
	}
	config.ServerName = address.Hostname()
	address.Host = "127.0.0.1:" + strconv.Itoa(local)
	config.Host = address.String()
	return config, server, stop, nil
}

// kcpAdminConfig is kcp's administrator credential in its root workspace.
func kcpAdminConfig(ctx context.Context, kubeconfig, podName string) (*rest.Config, error) {
	admin, err := readKCPAdminKubeconfig(ctx, kubeconfig, podName)
	if err != nil {
		return nil, err
	}
	adminConfig, err := clientcmd.Load(admin)
	if err != nil {
		return nil, fmt.Errorf("kcp admin kubeconfig: %w", err)
	}
	config, err := clientcmd.NewNonInteractiveClientConfig(*adminConfig, identity.RootContext, &clientcmd.ConfigOverrides{}, nil).ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("kcp admin kubeconfig, context %q: %w", identity.RootContext, err)
	}
	return config, nil
}

// forwardKCP forwards a local port to kcp's port in its Pod until stop is closed.
func forwardKCP(restConfig *rest.Config, clientset kubernetes.Interface, podName string) (int, chan struct{}, error) {
	transport, upgrader, err := spdy.RoundTripperFor(restConfig)
	if err != nil {
		return 0, nil, err
	}
	target := clientset.CoreV1().RESTClient().Post().Resource("pods").Namespace(constants.Namespace).Name(podName).SubResource("portforward").URL()
	dialer := spdy.NewDialer(upgrader, &http.Client{Transport: transport}, http.MethodPost, target)
	stop, ready := make(chan struct{}), make(chan struct{})
	forwarder, err := portforward.NewOnAddresses(dialer, []string{"127.0.0.1"}, []string{"0:6443"}, stop, ready, io.Discard, os.Stderr)
	if err != nil {
		return 0, nil, err
	}
	failed := make(chan error, 1)
	go func() { failed <- forwarder.ForwardPorts() }()
	select {
	case <-ready:
	case err := <-failed:
		return 0, nil, fmt.Errorf("port forward to %s: %w", podName, err)
	}
	ports, err := forwarder.GetPorts()
	if err != nil {
		close(stop)
		return 0, nil, err
	}
	return int(ports[0].Local), stop, nil
}

func readKCPAdminKubeconfig(ctx context.Context, kubeconfig, podName string) ([]byte, error) {
	waitCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	for {
		cmd := kubectlCommand(kubeconfig, "-n", constants.Namespace, "exec", podName, "--", "cat", constants.KCPDataDir+"/admin.kubeconfig")
		output, err := exec.CommandContext(waitCtx, cmd.Path, cmd.Args[1:]...).Output()
		if err == nil && len(output) > 0 {
			return output, nil
		}
		select {
		case <-waitCtx.Done():
			return nil, fmt.Errorf("wait for kcp admin kubeconfig: %w", waitCtx.Err())
		case <-time.After(2 * time.Second):
		}
	}
}
