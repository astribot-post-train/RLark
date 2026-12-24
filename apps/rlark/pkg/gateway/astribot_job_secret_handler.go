package gateway

import (
	"cmp"
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/distribution"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/yaml"
)

// A job secret is a set of key/value pairs created in RLark and delivered, as
// a Kubernetes Secret of the same name, to the namespace Jobs run in on every
// selected cluster. A Job refers to it by name; its values never appear in a
// Job. It travels the way storage class credentials do: a Replication
// declaration on the management plane, applied by each cluster's agent.
const (
	jobSecretLabel   = "rlark.io/job-secret"
	jobSecretVersion = "v1"
)

// Names RLark gives its own Secrets in that namespace are not available.
var jobSecretReservedPrefixes = []string{"rlark-", "jo-", "sc-", "ir-", "agent-"}

type jobSecretRequest struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Clusters    []string          `json:"clusters"`
	Data        map[string]string `json:"data"`
}

// storedJobSecret is what a listing returns: never the values.
type storedJobSecret struct {
	Version     string   `json:"version"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Clusters    []string `json:"clusters"`
	Keys        []string `json:"keys"`
	CreatedBy   string   `json:"createdBy,omitempty"`
	CreatedAt   string   `json:"createdAt,omitempty"`
}

func jobSecretReplicationName(name string) string { return "js-" + name + "-replication" }

// declared validates the request: it is what the declaration stores of itself.
func (req jobSecretRequest) declared() (storedJobSecret, error) {
	name := strings.TrimSpace(req.Name)
	if len(validation.IsDNS1123Subdomain(name)) != 0 || len(name) > 63 {
		return storedJobSecret{}, fmt.Errorf("invalid secret name %q", req.Name)
	}
	for _, prefix := range jobSecretReservedPrefixes {
		if strings.HasPrefix(name, prefix) {
			return storedJobSecret{}, fmt.Errorf("secret names starting with %q are reserved", prefix)
		}
	}
	if len(req.Clusters) == 0 || len(req.Data) == 0 {
		return storedJobSecret{}, fmt.Errorf("clusters and data are required")
	}
	clusters := slices.Sorted(slices.Values(req.Clusters))
	for _, cluster := range clusters {
		if len(validation.IsDNS1123Label(cluster)) != 0 {
			return storedJobSecret{}, fmt.Errorf("invalid cluster ID %q", cluster)
		}
	}
	size := 0
	for key, value := range req.Data {
		if len(validation.IsConfigMapKey(key)) != 0 {
			return storedJobSecret{}, fmt.Errorf("invalid key %q", key)
		}
		size += len(value)
	}
	if size > 512*1024 {
		return storedJobSecret{}, fmt.Errorf("secret data exceeds 512 KiB")
	}
	return storedJobSecret{
		Version: jobSecretVersion, Name: name, Description: req.Description, Clusters: clusters,
		Keys: slices.Sorted(maps.Keys(req.Data)),
	}, nil
}

// buildJobSecretReplication is the Secret the Jobs read, in the Delivery each cluster's agent applies, in the
// Replication that gives the clusters that Delivery.
func buildJobSecretReplication(namespace string, req jobSecretRequest) (*v1.Secret, error) {
	declared, err := req.declared()
	if err != nil {
		return nil, &jobSecretInvalid{err}
	}
	labels := map[string]string{jobSecretLabel: "true"}
	apply := distribution.ApplyPolicy{Mode: "ServerSideApply", ConflictPolicy: "Fail", DeletionPolicy: "Delete"}

	manifests, _ := yaml.Marshal([]v1.Secret{{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{
			Name: declared.Name, Namespace: apis.Namespace,
			Labels: map[string]string{"controller": "rlark", jobSecretLabel: "true"},
		},
		Type: v1.SecretTypeOpaque, StringData: req.Data,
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
		ObjectMeta: metav1.ObjectMeta{Name: jobSecretReplicationName(declared.Name), Namespace: namespace, Labels: labels},
		Type:       distribution.ReplicationSecretType,
		Data:       map[string][]byte{"secret": stored, "config": replicationConfig, "manifests": delivery},
	}, nil
}

// putJobSecret creates the declaration or, with replace, writes over the one of the same name.
func putJobSecret(
	ctx context.Context, client kubernetes.Interface, namespace, subject string, req jobSecretRequest, replace bool,
) error {
	secret, err := buildJobSecretReplication(namespace, req)
	if err != nil {
		return err
	}
	secrets := client.CoreV1().Secrets(namespace)
	if replace {
		current, err := secrets.Get(ctx, secret.Name, metav1.GetOptions{})
		if err == nil {
			return replaceJobSecret(ctx, client, current, secret)
		}
		if !errors.IsNotFound(err) {
			return err
		}
	}
	tenant.SetIdentity(secret, tenant.DefaultID, subject)
	_, err = secrets.Create(ctx, secret, metav1.CreateOptions{})
	return err
}

// replaceJobSecret gives the declaration that was read the data of the new one: a change of it since is a Conflict.
func replaceJobSecret(ctx context.Context, client kubernetes.Interface, current, declaration *v1.Secret) error {
	current.Data = declaration.Data
	_, err := client.CoreV1().Secrets(current.Namespace).Update(ctx, current, metav1.UpdateOptions{})
	return err
}

// managementSecrets holds what RLark keeps in Secrets of its own.
func (g *Gateway) managementSecrets() corev1client.SecretInterface {
	return g.rawClient.CoreV1().Secrets(g.managementNamespace())
}

type jobSecretInvalid struct{ error }

func (g *Gateway) respondJobSecretError(c *gin.Context, err error) {
	switch invalid := (*jobSecretInvalid)(nil); {
	case stderrors.As(err, &invalid):
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, err.Error())
	case errors.IsAlreadyExists(err):
		respondError(c, http.StatusConflict, CodeInvalidRequest, "a secret of this name exists")
	case errors.IsNotFound(err):
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "secret not found")
	default:
		respondKubeError(c, fmt.Sprintf("job secret: %v", err), err)
	}
}

func (g *Gateway) createJobSecret(c *gin.Context) {
	var req jobSecretRequest
	if !bindJSON(c, &req) {
		return
	}
	if err := putJobSecret(c.Request.Context(), g.rawClient, g.managementNamespace(), c.GetString(authSubjectKey), req, false); err != nil {
		g.respondJobSecretError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"success": true, "name": strings.TrimSpace(req.Name)})
}

// updateJobSecret replaces the clusters and all the values of a secret. A request without values gives the secret
// to the clusters it names with the values it has: a cluster is added to a secret without anybody handing its
// values over again.
func (g *Gateway) updateJobSecret(c *gin.Context) {
	var req jobSecretRequest
	if !bindJSON(c, &req) {
		return
	}
	req.Name = c.Param("name")
	ctx := c.Request.Context()
	current, err := g.managementSecrets().Get(ctx, jobSecretReplicationName(req.Name), metav1.GetOptions{})
	if err != nil {
		g.respondJobSecretError(c, err)
		return
	}
	if len(req.Data) == 0 {
		stored, err := readJobSecret(current)
		if err != nil {
			respondError(c, http.StatusInternalServerError, CodeInternalError, "the stored secret cannot be read")
			return
		}
		req.Data = stored.Data
		req.Description = cmp.Or(req.Description, stored.Description)
	}
	declaration, err := buildJobSecretReplication(current.Namespace, req)
	if err == nil {
		err = replaceJobSecret(ctx, g.rawClient, current, declaration)
	}
	if err != nil {
		g.respondJobSecretError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "name": req.Name})
}

func (g *Gateway) listJobSecrets(c *gin.Context) {
	secrets, err := g.managementSecrets().List(c.Request.Context(), metav1.ListOptions{LabelSelector: jobSecretLabel + "=true"})
	if err != nil {
		respondKubeError(c, fmt.Sprintf("list job secrets: %v", err), err)
		return
	}
	items := make([]storedJobSecret, 0, len(secrets.Items))
	for _, secret := range secrets.Items {
		var stored storedJobSecret
		if err := json.Unmarshal(secret.Data["secret"], &stored); err != nil {
			// The others are still shown.
			log.FromContext(c.Request.Context()).Error(err, "read the declaration of a job secret", "secret", secret.Name)
			continue
		}
		stored.CreatedBy = secret.Annotations[tenant.CreatedByAnnotation]
		stored.CreatedAt = stationidentity.Timestamp(&secret.CreationTimestamp)
		items = append(items, stored)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	c.JSON(http.StatusOK, gin.H{"success": true, "data": items})
}

func (g *Gateway) deleteJobSecret(c *gin.Context) {
	declaration := jobSecretReplicationName(c.Param("name"))
	if err := g.managementSecrets().Delete(c.Request.Context(), declaration, metav1.DeleteOptions{}); err != nil {
		g.respondJobSecretError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// readJobSecret is the request a job secret's declaration was built from: what it stores of itself, and the values
// of the Secret its delivery declares.
func readJobSecret(declaration *v1.Secret) (jobSecretRequest, error) {
	var stored storedJobSecret
	var deliveries, delivered []v1.Secret
	if err := json.Unmarshal(declaration.Data["secret"], &stored); err != nil {
		return jobSecretRequest{}, err
	}
	if err := yaml.Unmarshal(declaration.Data["manifests"], &deliveries); err != nil || len(deliveries) != 1 {
		return jobSecretRequest{}, fmt.Errorf("the declaration of %s holds no delivery: %v", declaration.Name, err)
	}
	if err := yaml.Unmarshal(deliveries[0].Data["manifests"], &delivered); err != nil || len(delivered) != 1 {
		return jobSecretRequest{}, fmt.Errorf("the delivery of %s holds no secret: %v", declaration.Name, err)
	}
	return jobSecretRequest{Name: stored.Name, Description: stored.Description, Clusters: stored.Clusters, Data: delivered[0].StringData}, nil
}

// storedJobSecretOf is the declaration of the job secret name and the request it was built from.
func (g *Gateway) storedJobSecretOf(ctx context.Context, name string) (*v1.Secret, jobSecretRequest, error) {
	declaration, err := g.managementSecrets().Get(ctx, jobSecretReplicationName(name), metav1.GetOptions{})
	if err != nil {
		return nil, jobSecretRequest{}, err
	}
	stored, err := readJobSecret(declaration)
	return declaration, stored, err
}

// changeJobSecret changes a job secret that exists, anew from what is stored when somebody else wrote it meanwhile.
// Nothing is written when change reports false.
func (g *Gateway) changeJobSecret(ctx context.Context, name string, change func(stored *jobSecretRequest) bool) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current, stored, err := g.storedJobSecretOf(ctx, name)
		if err != nil || !change(&stored) {
			return err
		}
		declaration, err := buildJobSecretReplication(current.Namespace, stored)
		if err != nil {
			return err
		}
		return replaceJobSecret(ctx, g.rawClient, current, declaration)
	})
}

// distributeJobSecret delivers one of RLark's secret objects to one more cluster, its values as they are.
func (g *Gateway) distributeJobSecret(ctx context.Context, name, cluster string) error {
	err := g.changeJobSecret(ctx, name, func(stored *jobSecretRequest) bool {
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
