// Package stationmember registers a member cluster with the site's Station: what the cluster runs for it (the
// member RBAC, Station API's CA, the station agents) and how the management plane reaches its API (the credentials
// station-api and station-controller read from kcp). The Gateway does it for a cluster it makes; rlarkctl station
// register for one made otherwise (the cluster Station itself runs in). The manifests are the release's tree's.
package stationmember

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning/ownership"
	"github.com/rlinf/rlark/astribot/station/memberclient"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
)

const (
	// Namespace is Station's in a member cluster.
	Namespace = "station-system"

	credentialNamespace          = "station-member-credentials"
	operationCredentialNamespace = "station-operation-member-credentials"
)

// Manifests are the release's tree's files a member cluster is given (astribot/station/deploy).
type Manifests struct {
	MemberRBAC, OperationRBAC, StationAgent string
}

// Registration is what a member cluster is registered with.
type Registration struct {
	// Cluster is the cluster's name; APIName the name the API's certificate holds (the control plane's name in the
	// SiteNetwork's names), which the credentials verify it by.
	Cluster, APIName string
	ProvisionUID     types.UID
	// StationAPIURL is Station API as the cluster's agents reach it (https://host:port); StationAPICA its CA.
	StationAPIURL string
	StationAPICA  []byte
	// AgentImage and WireguardImage are the station agents'; PullSecret the image registry credential RLark
	// delivers into station-system, by its id (ir-…).
	AgentImage, WireguardImage, PullSecret string
	Manifests                              Manifests
}

// Register installs Station's part into the member and stores, in kcp, how station-api and station-controller reach
// the member's API. Done again, it changes nothing that is as it should be.
func Register(ctx context.Context, m *Member, management kubernetes.Interface, r Registration) error {
	if err := installAgents(ctx, m, r); err != nil {
		return err
	}
	reader, err := m.Token(ctx, Namespace, "station-api-reader", "station-api-reader-token")
	if err != nil {
		return err
	}
	agent, err := m.Client.CoreV1().ServiceAccounts(Namespace).Get(ctx, "station-agent", metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("the ServiceAccount station-agent: %w", err)
	}
	readerConfig, err := m.Kubeconfig(r.APIName, reader)
	if err != nil {
		return err
	}
	name := memberclient.SecretName(r.Cluster)
	annotations := map[string]string{memberclient.ClusterIDAnnotation: r.Cluster}
	if err := putCredential(ctx, management, r.ProvisionUID, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: credentialNamespace, Annotations: annotations},
		Data: map[string][]byte{
			memberclient.KubeconfigKey: readerConfig, "service-account-namespace": []byte(Namespace), "service-account-name": []byte("station-agent"),
			"service-account-uid": []byte(agent.UID), "audience": []byte("station.rlark.io"),
		},
	}); err != nil {
		return fmt.Errorf("store Station's member credential: %w", err)
	}
	if err := m.Apply(ctx, r.Manifests.OperationRBAC); err != nil {
		return fmt.Errorf("Station's node operation RBAC: %w", err)
	}
	operator, err := m.Token(ctx, Namespace, "station-node-operator", "station-node-operator-token")
	if err != nil {
		return err
	}
	operatorConfig, err := m.Kubeconfig(r.APIName, operator)
	if err != nil {
		return err
	}
	if err := putCredential(ctx, management, r.ProvisionUID, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: operationCredentialNamespace, Annotations: annotations},
		Data:       map[string][]byte{memberclient.KubeconfigKey: operatorConfig},
	}); err != nil {
		return fmt.Errorf("store Station's node operation credential: %w", err)
	}
	return nil
}

// installAgents applies Station's member RBAC, its CA and its agents.
func installAgents(ctx context.Context, m *Member, r Registration) error {
	if err := m.Apply(ctx, r.Manifests.MemberRBAC); err != nil {
		return fmt.Errorf("Station's member RBAC: %w", err)
	}
	caSecret, _ := json.Marshal(&corev1.Secret{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{Name: "station-api-ca", Namespace: Namespace},
		Data:       map[string][]byte{"ca.crt": r.StationAPICA},
	})
	if err := m.Apply(ctx, string(caSecret)); err != nil {
		return err
	}
	manifest := strings.NewReplacer(
		"https://REPLACE_STATION_API_ENDPOINT", r.StationAPIURL,
		"REPLACE_REGISTERED_CLUSTER_ID", r.Cluster,
		"REPLACE_RLARK_IMAGE", r.AgentImage,
		"REPLACE_PRIVATE_WIREGUARD_IMAGE", r.WireguardImage,
		"REPLACE_IMAGE_PULL_SECRET", r.PullSecret,
	).Replace(r.Manifests.StationAgent)
	if err := m.Apply(ctx, manifest); err != nil {
		return fmt.Errorf("Station's agents: %w", err)
	}
	return nil
}

// putCredential writes a member cluster's credential into kcp, in a namespace of such credentials, owned
// by the cluster's provisioning when it has one.
func putCredential(ctx context.Context, management kubernetes.Interface, owner types.UID, secret *corev1.Secret) error {
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: secret.Namespace}}
	if _, err := management.CoreV1().Namespaces().Create(ctx, namespace, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
		return err
	}
	secrets := management.CoreV1().Secrets(secret.Namespace)
	if owner != "" {
		return ownership.WriteCredential(ctx, secrets, secret, owner)
	}
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current, err := secrets.Get(ctx, secret.Name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			_, err = secrets.Create(ctx, secret, metav1.CreateOptions{})
			return err
		}
		if err != nil {
			return err
		}
		current.Data, current.Annotations = secret.Data, secret.Annotations
		_, err = secrets.Update(ctx, current, metav1.UpdateOptions{})
		return err
	})
}
