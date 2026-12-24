package stationmember

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"k8s.io/utils/ptr"
)

// Member is a member cluster, reached as its administrator.
type Member struct {
	Config  *rest.Config
	Client  kubernetes.Interface
	Dynamic dynamic.Interface
	mapper  *restmapper.DeferredDiscoveryRESTMapper
}

func New(config *rest.Config) (*Member, error) {
	client, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, err
	}
	dyn, err := dynamic.NewForConfig(config)
	if err != nil {
		return nil, err
	}
	disco, err := discovery.NewDiscoveryClientForConfig(config)
	if err != nil {
		return nil, err
	}
	mapper := restmapper.NewDeferredDiscoveryRESTMapper(memory.NewMemCacheClient(disco))
	return &Member{Config: config, Client: client, Dynamic: dyn, mapper: mapper}, nil
}

// Apply applies every object of a manifest, as the Gateway's field manager.
func (m *Member) Apply(ctx context.Context, manifest string) error {
	decoder := utilyaml.NewYAMLOrJSONDecoder(strings.NewReader(manifest), 4096)
	for {
		object := &unstructured.Unstructured{}
		if err := decoder.Decode(&object.Object); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if len(object.Object) == 0 {
			continue
		}
		gvk := object.GroupVersionKind()
		mapping, err := m.mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
		if err != nil {
			return fmt.Errorf("%s %s: %w", gvk.Kind, object.GetName(), err)
		}
		resource := m.Dynamic.Resource(mapping.Resource)
		var client dynamic.ResourceInterface = resource
		if mapping.Scope.Name() == meta.RESTScopeNameNamespace {
			client = resource.Namespace(object.GetNamespace())
		}
		data, err := json.Marshal(object.Object)
		if err != nil {
			return err
		}
		options := metav1.PatchOptions{FieldManager: "rlark-gateway", Force: ptr.To(true)}
		if _, err := client.Patch(ctx, object.GetName(), types.ApplyPatchType, data, options); err != nil {
			return fmt.Errorf("%s %s: %w", gvk.Kind, object.GetName(), err)
		}
	}
}

// Token is the long-lived token of a ServiceAccount, by a Secret of its own.
func (m *Member) Token(ctx context.Context, namespace, serviceAccount, secret string) (string, error) {
	_, err := m.Client.CoreV1().Secrets(namespace).Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name: secret, Namespace: namespace, Annotations: map[string]string{corev1.ServiceAccountNameKey: serviceAccount},
		},
		Type: corev1.SecretTypeServiceAccountToken,
	}, metav1.CreateOptions{})
	if err != nil && !apierrors.IsAlreadyExists(err) {
		return "", fmt.Errorf("the token Secret %s/%s: %w", namespace, secret, err)
	}
	filled, err := identity.WaitToken(ctx, m.Client, namespace, secret)
	if err != nil {
		return "", err
	}
	return string(filled.Data[corev1.ServiceAccountTokenKey]), nil
}

// kubeconfig is how the management plane reaches the member's API as one of Station's ServiceAccounts there: at the
// address the member is reached at here (m.Config.Host: the address the SiteNetwork's names give the control plane's
// name), verified as name, the name the API's certificate holds. station-controller keeps the address at what the
// names say.
func (m *Member) kubeconfig(ctx context.Context, serviceAccount, name string) ([]byte, error) {
	token, err := m.Token(ctx, Namespace, serviceAccount, serviceAccount+"-token")
	if err != nil {
		return nil, err
	}
	config := clientcmdapi.NewConfig()
	config.Clusters["member"] = &clientcmdapi.Cluster{
		Server: m.Config.Host, CertificateAuthorityData: m.Config.CAData, TLSServerName: name,
	}
	config.AuthInfos["member"] = &clientcmdapi.AuthInfo{Token: token}
	config.Contexts["member"] = &clientcmdapi.Context{Cluster: "member", AuthInfo: "member"}
	config.CurrentContext = "member"
	return clientcmd.Write(*config)
}

// DaemonSetReady waits until a DaemonSet runs its current Pods on every node it wants.
func (m *Member) DaemonSetReady(ctx context.Context, namespace, name string, within time.Duration) (string, error) {
	var found *appsv1.DaemonSet
	err := wait.PollUntilContextTimeout(ctx, 5*time.Second, within, true, func(ctx context.Context) (bool, error) {
		ds, err := m.Client.AppsV1().DaemonSets(namespace).Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			found = nil
			return false, nil
		}
		if err != nil {
			return false, err
		}
		found = ds
		return runsCurrentPods(ds), nil
	})
	switch {
	case err != nil && (ctx.Err() != nil || !wait.Interrupted(err)):
		return "", err
	case found == nil:
		return "", fmt.Errorf("DaemonSet %s/%s is not there after %s", namespace, name, within)
	case err != nil:
		return "", fmt.Errorf("DaemonSet %s/%s is %d/%d ready after %s", namespace, name, found.Status.NumberReady, found.Status.DesiredNumberScheduled, within)
	}
	return fmt.Sprintf("%s %d/%d", name, found.Status.NumberReady, found.Status.DesiredNumberScheduled), nil
}

// runsCurrentPods says whether every node the DaemonSet wants runs a ready Pod of its current template.
func runsCurrentPods(ds *appsv1.DaemonSet) bool {
	wanted, status := ds.Status.DesiredNumberScheduled, ds.Status
	return status.ObservedGeneration >= ds.Generation && wanted > 0 &&
		status.NumberReady == wanted && status.UpdatedNumberScheduled == wanted
}
