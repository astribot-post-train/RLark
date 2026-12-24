package gateway

// The storages of this site: S3, SMB and host directories, declared once on the management plane. The official
// storage_handler.go keeps the provider list and the file operations.

import (
	stderrors "errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/astribot/storageconfig"
	"github.com/rlinf/rlark/apps/rlark/astribot/storageref"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"k8s.io/apimachinery/pkg/api/errors"
)

// StorageClassData 定义StorageClass的响应数据结构.
type StorageClassData struct {
	Name             string   `json:"name"`
	StorageClassName string   `json:"storageClassName"`
	Clusters         []string `json:"clusters"`
	Description      string   `json:"description"`
	Bucket           string   `json:"bucket"`
	Provider         string   `json:"provider"`
	Endpoint         string   `json:"endpoint"`
	Region           string   `json:"region"`
	PathStyle        bool     `json:"pathStyle"`
	AccessKeyId      string   `json:"accessKeyId"`
	TenantID         string   `json:"tenantID"`
	CreatedBy        string   `json:"createdBy,omitempty"`
	CreatedAt        string   `json:"createdAt"`
	storageconfig.ClassView
}

func storageClassData(class storageconfig.Class, clusters []string, view storageconfig.ClassView) *StorageClassData {
	stored := class.Stored
	accessKeyID := ""
	if stored.Type == storageref.TypeS3 {
		accessKeyID = storageconfig.MaskAccessKeyID(stored.AccessKeyID)
	}
	return &StorageClassData{
		Name:             stored.Name,
		Description:      stored.Description,
		StorageClassName: class.ID,
		Clusters:         clusters,
		Provider:         stored.Provider,
		Endpoint:         stored.Endpoint,
		Bucket:           stored.Bucket,
		Region:           stored.Region,
		PathStyle:        stored.PathStyle,
		AccessKeyId:      accessKeyID,
		TenantID:         tenant.IDOf(class.Secret),
		CreatedBy:        class.Secret.Annotations[tenant.CreatedByAnnotation],
		CreatedAt:        class.Secret.CreationTimestamp.UTC().Format(time.RFC3339),
		ClassView:        view,
	}
}

// listStorageClass reads StorageClass declarations from the management plane.
// The distribution controllers own delivery to the data plane, so listing does
// not need to contact cluster agents.
func (g *Gateway) listStorageClass(c *gin.Context) {
	secrets, err := storageconfig.ListClassSecrets(c.Request.Context(), g.rawClient, g.managementNamespace())
	if err != nil {
		respondKubeError(c, fmt.Sprintf("list storage class replications: %v", err), err)
		return
	}
	requestedClusters := parseStorageClassClusters(c.Query("clusters"))
	data := make(map[string]*StorageClassData, len(secrets))
	for i := range secrets {
		class, err := storageconfig.ClassFromSecret(&secrets[i])
		if err != nil {
			log.FromContext(c.Request.Context()).Error(err, "invalid storage class replication", "secret", secrets[i].Name)
			respondError(c, http.StatusInternalServerError, CodeInternalError, "invalid storage class data")
			return
		}
		stored := class.Stored
		clusters := stored.Clusters
		if len(requestedClusters) != 0 {
			clusters = intersectStorageClassClusters(clusters, requestedClusters)
			if len(clusters) == 0 {
				continue
			}
		}
		view, err := storageconfig.DescribeClass(class.ID, stored)
		if err != nil {
			respondError(c, http.StatusInternalServerError, CodeInternalError, "invalid storage mount policy")
			return
		}
		data[stored.Name] = storageClassData(class, clusters, view)
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "success": true})
}

func parseStorageClassClusters(value string) map[string]struct{} {
	clusters := map[string]struct{}{}
	for _, cluster := range strings.Split(value, ",") {
		cluster = strings.TrimSpace(cluster)
		if cluster != "" {
			clusters[cluster] = struct{}{}
		}
	}
	return clusters
}

func intersectStorageClassClusters(clusters []string, requested map[string]struct{}) []string {
	filtered := make([]string, 0, len(clusters))
	for _, cluster := range clusters {
		if _, ok := requested[cluster]; ok {
			filtered = append(filtered, cluster)
		}
	}
	return filtered
}

const CodeStorageClassRequiredFields = "STORAGE_CLASS_REQUIRED_FIELDS"

// createStorageClass stores a Replication declaration. The Replication and
// Delivery controllers apply the StorageClass bundle to selected clusters.
func (g *Gateway) createStorageClass(c *gin.Context) {
	var req storageconfig.ClassRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, err.Error())
		return
	}
	if !g.borrowStorageCredentials(c, &req) {
		return
	}
	stored, ok := acceptedStorageClass(c, req)
	if !ok {
		return
	}
	if !g.storageNameFree(c, stored.Name) {
		return
	}
	class, err := storageconfig.CreateClass(c.Request.Context(), g.rawClient, g.managementNamespace(), stored, c.GetString(authSubjectKey))
	if err != nil {
		if stderrors.Is(err, storageconfig.ErrClassIDAllocation) {
			respondError(c, http.StatusInternalServerError, CodeInternalError, err.Error())
		} else {
			respondKubeError(c, fmt.Sprintf("create storage class replication: %v", err), err)
		}
		return
	}
	if !g.storageDeclarationWritten(c, class) {
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// updateStorageClass updates the Replication declaration selected by the legacy
// name route while retaining its stable internal identity.
func (g *Gateway) updateStorageClass(c *gin.Context) {
	name := c.Param("name")
	var req storageconfig.ClassRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, err.Error())
		return
	}
	if req.Name == "" {
		req.Name = name
	}
	class, ok := g.prepareStorageUpdate(c, name, &req)
	if !ok {
		return
	}
	stored, ok := acceptedStorageClass(c, req)
	if !ok {
		return
	}
	class.Stored = stored
	if err := storageconfig.UpdateClass(c.Request.Context(), g.rawClient, class); err != nil {
		respondStorageDeclarationError(c, "update", err)
		return
	}
	if !g.storageDeclarationWritten(c, class, name, stored.Name) {
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// deleteStorageClass deletes the Replication declaration selected by the legacy
// name route. Distribution finalizers clean up Delivery declarations and local objects.
func (g *Gateway) deleteStorageClass(c *gin.Context) {
	name := c.Param("name")
	class, err := storageconfig.ClassByName(c.Request.Context(), g.rawClient, g.managementNamespace(), name)
	if err != nil {
		respondStorageDeclarationError(c, "get", err)
		return
	}
	if err := storageconfig.DeleteDeclaration(c.Request.Context(), g.rawClient, class.Secret); err != nil {
		respondStorageDeclarationError(c, "delete", err)
		return
	}
	class.Stored.ClusterMountEndpoints = nil // its endpoint declarations go with it
	if !g.storageDeclarationWritten(c, class, name) {
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// validateStorageClassCredentials asks the storage itself; tests replace it.
var validateStorageClassCredentials = storageconfig.ValidateClassCredentials

// acceptedStorageClass is a request in its stored form, once its fields and its access to the storage were checked.
func acceptedStorageClass(c *gin.Context, req storageconfig.ClassRequest) (storageconfig.StoredClass, bool) {
	stored, err := storageconfig.NormalizeClass(req)
	var missing *storageconfig.RequiredFieldsError
	if stderrors.As(err, &missing) {
		respondErrorWithDetails(c, http.StatusBadRequest, CodeStorageClassRequiredFields, missing.Error(), map[string]any{"fields": missing.Fields})
		return stored, false
	}
	if err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, err.Error())
		return stored, false
	}
	if err := validateStorageClassCredentials(c.Request.Context(), stored); err != nil {
		log.FromContext(c.Request.Context()).Error(err, "storage credential validation failed")
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, storageconfig.CredentialErrorMessage(err))
		return stored, false
	}
	return stored, true
}

// borrowStorageCredentials gives a new storage the provider, endpoint, region
// and access key of the storage its credentials_from names.
func (g *Gateway) borrowStorageCredentials(c *gin.Context, req *storageconfig.ClassRequest) bool {
	if req.CredentialsFrom == "" {
		return true
	}
	source, err := storageconfig.ClassByName(c.Request.Context(), g.rawClient, g.managementNamespace(), req.CredentialsFrom)
	if err != nil {
		respondKubeError(c, fmt.Sprintf("get storage class %q: %v", req.CredentialsFrom, err), err)
		return false
	}
	req.CopyCredentials(source.Stored)
	return true
}

// storageNameFree answers 409 when a storage already has the name: volumes
// name a storage by its name.
func (g *Gateway) storageNameFree(c *gin.Context, name string) bool {
	_, err := storageconfig.ClassByName(c.Request.Context(), g.rawClient, g.managementNamespace(), name)
	if err == nil {
		respondError(c, http.StatusConflict, CodeResourceAlreadyExists, fmt.Sprintf("storage %q already exists", name))
		return false
	}
	if !errors.IsNotFound(err) {
		respondKubeError(c, fmt.Sprintf("get storage class replication: %v", err), err)
		return false
	}
	return true
}

// prepareStorageUpdate reads the declaration an update replaces: the type cannot
// change; a different name in the body renames the storage (it keeps its id,
// so its StorageClasses keep their names, volumes name it by the new name, and
// Pods that already run keep their mounts); what the body omits keeps its
// stored value. It returns the declaration as it was.
func (g *Gateway) prepareStorageUpdate(c *gin.Context, name string, req *storageconfig.ClassRequest) (storageconfig.Class, bool) {
	class, err := storageconfig.ClassByName(c.Request.Context(), g.rawClient, g.managementNamespace(), name)
	if err != nil {
		respondStorageDeclarationError(c, "get", err)
		return class, false
	}
	if err := req.ApplyUpdateDefaults(class.Stored); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, err.Error())
		return class, false
	}
	if renamed := strings.TrimSpace(req.Name); renamed != name && !g.storageNameFree(c, renamed) {
		return class, false
	}
	return class, true
}

// storageDeclarationWritten follows a created, updated or deleted primary
// declaration: the object clients cached under names are dropped and the
// storage's endpoint declarations are made the rendered ones.
func (g *Gateway) storageDeclarationWritten(c *gin.Context, class storageconfig.Class, names ...string) bool {
	g.invalidateStorageClients(names...)
	if err := storageconfig.SyncEndpointSecrets(c.Request.Context(), g.rawClient, class); err != nil {
		respondKubeError(c, err.Error(), err)
		return false
	}
	return true
}

// respondStorageDeclarationError answers a request whose storage declaration could not be read or written.
func respondStorageDeclarationError(c *gin.Context, verb string, err error) {
	if errors.IsNotFound(err) {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "storage class not found")
		return
	}
	respondKubeError(c, fmt.Sprintf("%s storage class replication: %v", verb, err), err)
}

// errStorageBrowsingUnsupported is returned for storage types without an
// object API in the gateway (SMB is only mounted by the CSI driver).
var errStorageBrowsingUnsupported = stderrors.New("storage class type does not support file browsing")

func respondStorageClientError(c *gin.Context, err error) {
	if stderrors.Is(err, errStorageBrowsingUnsupported) {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, err.Error())
		return
	}
	respondError(c, http.StatusInternalServerError, CodeUpstreamUnavailable, err.Error())
}
