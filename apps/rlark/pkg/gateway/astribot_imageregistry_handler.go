package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/registry"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	corev1 "k8s.io/api/core/v1"
)

// auditRegistryPasswordAccess records authorization outcomes without credential values.
func (g *Gateway) auditRegistryPasswordAccess() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Next()
		log.FromContext(c.Request.Context()).WithName("audit").Info("image registry password access",
			"actor", actorOf(c), "registryID", c.Param("id"), "status", c.Writer.Status())
	}
}

func (g *Gateway) handleGetImageRegistryPassword(c *gin.Context) {
	account, ok := g.registryAccount(c)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, gin.H{"password": account.Password})
}

func registryCredentialIn(secret *corev1.Secret) (credential storedImageRegistryCredential, err error) {
	err = json.Unmarshal(secret.Data[common.ImageRegistryCredentialDataKey], &credential)
	return credential, err
}

// imagePullSecretsOf is every image registry credential whose cluster selection takes the cluster in, as the
// Secret the delivery makes of it in the cluster's rlark-system.
func (g *Gateway) imagePullSecretsOf(ctx context.Context, clusterID string) ([]registry.ImagePullSecret, error) {
	secrets, err := listImageRegistrySecrets(ctx, g.rawClient, g.managementNamespace())
	if err != nil {
		return nil, err
	}
	out := []registry.ImagePullSecret{}
	for i := range secrets {
		id, ok := parseImageRegistryID(secrets[i].Name)
		if !ok {
			continue
		}
		credential, err := registryCredentialIn(&secrets[i])
		if err != nil {
			return nil, fmt.Errorf("decode image registry %s: %w", id, err)
		}
		selection := credential.ClusterSelection
		selected := selection.Mode == clusterSelectionSelected && slices.Contains(selection.Clusters, clusterID)
		if selection.Mode != clusterSelectionAll && !selected {
			continue
		}
		config, err := buildDockerConfigJSON(credential.Registry, credential.Username, credential.Password)
		if err != nil {
			return nil, err
		}
		out = append(out, registry.ImagePullSecret{Name: imageRegistryCredentialName(id), DockerConfigJSON: string(config)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// withStationSecret is the registry's pull Secret also where Station's own Pods are: its DaemonSets name it
// (station-agent.yaml).
func withStationSecret(dockerSecret corev1.Secret) []corev1.Secret {
	stationSecret := *dockerSecret.DeepCopy()
	stationSecret.Namespace = identity.StationNamespace
	return []corev1.Secret{dockerSecret, stationSecret}
}

// givenOr is the username or password an update names, else the stored one. An update leaves out the username and the password
// (updateImageRegistryRequest) to keep them, so a change of the registry's name or of the clusters it goes to needs
// nobody to know the account.
func givenOr(given *string, stored string) string {
	if given != nil {
		return *given
	}
	return stored
}
