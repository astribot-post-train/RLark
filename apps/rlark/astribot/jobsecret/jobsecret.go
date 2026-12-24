// Package jobsecret keeps job secrets: sets of key/value pairs created in RLark and delivered, each as a Kubernetes
// Secret of the same name, to the namespace Jobs run in on every selected cluster. A Job refers to one by name; its
// values never appear in a Job. It travels the way storage class credentials do: a Replication declaration on the
// management plane, applied by each cluster's agent.
package jobsecret

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"

	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/yaml"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/distribution"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

const (
	label   = "rlark.io/job-secret"
	version = "v1"
)

// Names RLark gives its own Secrets in that namespace are not available.
var reservedPrefixes = []string{"rlark-", "jo-", "sc-", "ir-", "agent-"}

// Secret is a job secret as it is asked for, with its values.
type Secret struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Clusters    []string          `json:"clusters"`
	Data        map[string]string `json:"data"`
}

// Stored is what a declaration says of its job secret, and a listing returns: never the values.
type Stored struct {
	Version     string   `json:"version"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Clusters    []string `json:"clusters"`
	Keys        []string `json:"keys"`
	CreatedBy   string   `json:"createdBy,omitempty"`
	CreatedAt   string   `json:"createdAt,omitempty"`
}

func DeclarationName(name string) string { return "js-" + name + "-replication" }

// declared validates the secret: it is what the declaration stores of itself.
func (secret Secret) declared() (Stored, error) {
	name := strings.TrimSpace(secret.Name)
	if len(validation.IsDNS1123Subdomain(name)) != 0 || len(name) > 63 {
		return Stored{}, fmt.Errorf("invalid secret name %q", secret.Name)
	}
	for _, prefix := range reservedPrefixes {
		if strings.HasPrefix(name, prefix) {
			return Stored{}, fmt.Errorf("secret names starting with %q are reserved", prefix)
		}
	}
	if len(secret.Clusters) == 0 || len(secret.Data) == 0 {
		return Stored{}, fmt.Errorf("clusters and data are required")
	}
	clusters := slices.Sorted(slices.Values(secret.Clusters))
	for _, cluster := range clusters {
		if len(validation.IsDNS1123Label(cluster)) != 0 {
			return Stored{}, fmt.Errorf("invalid cluster ID %q", cluster)
		}
	}
	size := 0
	for key, value := range secret.Data {
		if len(validation.IsConfigMapKey(key)) != 0 {
			return Stored{}, fmt.Errorf("invalid key %q", key)
		}
		size += len(value)
	}
	if size > 512*1024 {
		return Stored{}, fmt.Errorf("secret data exceeds 512 KiB")
	}
	return Stored{
		Version: version, Name: name, Description: secret.Description, Clusters: clusters,
		Keys: slices.Sorted(maps.Keys(secret.Data)),
	}, nil
}

// Declaration is the Secret the Jobs read, in the Delivery each cluster's agent applies, in the Replication that gives
// the clusters that Delivery.
func Declaration(namespace string, secret Secret) (*v1.Secret, error) {
	declared, err := secret.declared()
	if err != nil {
		return nil, refuse.Invalid(err.Error())
	}
	labels := map[string]string{label: "true"}
	apply := distribution.ApplyPolicy{Mode: "ServerSideApply", ConflictPolicy: "Fail", DeletionPolicy: "Delete"}

	manifests, _ := yaml.Marshal([]v1.Secret{{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{
			Name: declared.Name, Namespace: apis.Namespace,
			Labels: map[string]string{"controller": "rlark", label: "true"},
		},
		Type: v1.SecretTypeOpaque, StringData: secret.Data,
	}})
	deliveryConfig, _ := yaml.Marshal(distribution.Config{Apply: apply})
	delivery, _ := yaml.Marshal([]v1.Secret{{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{Name: "js-" + declared.Name + "-delivery", Labels: labels},
		Type:       distribution.DeliverySecretType,
		Data:       map[string][]byte{"config": deliveryConfig, "manifests": manifests},
	}})
	replication := distribution.Config{Apply: apply}
	replication.Targets.Namespaces = &distribution.GlobSelector{Include: declared.Clusters, Exclude: []string{apis.Namespace}}
	replicationConfig, _ := yaml.Marshal(replication)
	stored, _ := json.Marshal(declared)
	return &v1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: DeclarationName(declared.Name), Namespace: namespace, Labels: labels},
		Type:       distribution.ReplicationSecretType,
		Data:       map[string][]byte{"secret": stored, "config": replicationConfig, "manifests": delivery},
	}, nil
}

// Store keeps the declarations among the Secrets of the management plane's Namespace.
type Store struct {
	Secrets   corev1client.SecretInterface
	Namespace string
}

// Create refuses a name that is taken.
func (s Store) Create(ctx context.Context, subject string, secret Secret) error {
	declaration, err := Declaration(s.Namespace, secret)
	if err != nil {
		return err
	}
	tenant.SetIdentity(declaration, tenant.DefaultID, subject)
	_, err = s.Secrets.Create(ctx, declaration, metav1.CreateOptions{})
	return err
}

// Put writes over the declaration of the name or creates it.
func (s Store) Put(ctx context.Context, subject string, secret Secret) error {
	current, err := s.Secrets.Get(ctx, DeclarationName(strings.TrimSpace(secret.Name)), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return s.Create(ctx, subject, secret)
	}
	if err != nil {
		return err
	}
	return s.replace(ctx, current, secret)
}

// replace gives the declaration that was read the data of the secret: a change of it since is a Conflict.
func (s Store) replace(ctx context.Context, current *v1.Secret, secret Secret) error {
	declaration, err := Declaration(current.Namespace, secret)
	if err != nil {
		return err
	}
	current.Data = declaration.Data
	_, err = s.Secrets.Update(ctx, current, metav1.UpdateOptions{})
	return err
}

// Update replaces the clusters and all the values of a secret that exists. One without values keeps those it has: a
// cluster is added to a secret without anybody handing its values over again.
func (s Store) Update(ctx context.Context, secret Secret) error {
	current, err := s.Secrets.Get(ctx, DeclarationName(secret.Name), metav1.GetOptions{})
	if err != nil {
		return err
	}
	if len(secret.Data) == 0 {
		stored, err := Read(current)
		if err != nil {
			return refuse.New(http.StatusInternalServerError, "", "the stored secret cannot be read")
		}
		secret.Data = stored.Data
		secret.Description = cmp.Or(secret.Description, stored.Description)
	}
	return s.replace(ctx, current, secret)
}

// Read is the secret a declaration was built from: what it stores of itself, and the values of the Secret its delivery
// declares.
func Read(declaration *v1.Secret) (Secret, error) {
	var stored Stored
	var deliveries, delivered []v1.Secret
	if err := json.Unmarshal(declaration.Data["secret"], &stored); err != nil {
		return Secret{}, err
	}
	if err := yaml.Unmarshal(declaration.Data["manifests"], &deliveries); err != nil || len(deliveries) != 1 {
		return Secret{}, fmt.Errorf("the declaration of %s holds no delivery: %v", declaration.Name, err)
	}
	if err := yaml.Unmarshal(deliveries[0].Data["manifests"], &delivered); err != nil || len(delivered) != 1 {
		return Secret{}, fmt.Errorf("the delivery of %s holds no secret: %v", declaration.Name, err)
	}
	return Secret{Name: stored.Name, Description: stored.Description, Clusters: stored.Clusters, Data: delivered[0].StringData}, nil
}

// Get is the declaration of the job secret name and the secret it was built from.
func (s Store) Get(ctx context.Context, name string) (*v1.Secret, Secret, error) {
	declaration, err := s.Secrets.Get(ctx, DeclarationName(name), metav1.GetOptions{})
	if err != nil {
		return nil, Secret{}, err
	}
	stored, err := Read(declaration)
	return declaration, stored, err
}

// Change changes a job secret that exists, anew from what is stored when somebody else wrote it meanwhile. Nothing is
// written when change reports false.
func (s Store) Change(ctx context.Context, name string, change func(stored *Secret) bool) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current, stored, err := s.Get(ctx, name)
		if err != nil || !change(&stored) {
			return err
		}
		return s.replace(ctx, current, stored)
	})
}

// Distribute delivers one of RLark's secret objects to one more cluster, its values as they are.
func (s Store) Distribute(ctx context.Context, name, cluster string) error {
	err := s.Change(ctx, name, func(stored *Secret) bool {
		if slices.Contains(stored.Clusters, cluster) {
			return false
		}
		stored.Clusters = append(stored.Clusters, cluster)
		return true
	})
	if err != nil {
		return fmt.Errorf("RLark's secret object %s: %w", name, err)
	}
	return nil
}

// List is what every declaration says of its secret, by name.
func (s Store) List(ctx context.Context) ([]Stored, error) {
	declarations, err := s.Secrets.List(ctx, metav1.ListOptions{LabelSelector: label + "=true"})
	if err != nil {
		return nil, err
	}
	items := make([]Stored, 0, len(declarations.Items))
	for _, declaration := range declarations.Items {
		var stored Stored
		if err := json.Unmarshal(declaration.Data["secret"], &stored); err != nil {
			// The others are still shown.
			log.FromContext(ctx).Error(err, "read the declaration of a job secret", "secret", declaration.Name)
			continue
		}
		stored.CreatedBy = declaration.Annotations[tenant.CreatedByAnnotation]
		stored.CreatedAt = stationidentity.Timestamp(&declaration.CreationTimestamp)
		items = append(items, stored)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items, nil
}

func (s Store) Delete(ctx context.Context, name string) error {
	return s.Secrets.Delete(ctx, DeclarationName(name), metav1.DeleteOptions{})
}
