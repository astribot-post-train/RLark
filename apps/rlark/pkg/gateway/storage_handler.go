package gateway

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/astribot/storageconfig"
	"github.com/rlinf/rlark/apps/rlark/astribot/storageref"
	"github.com/rlinf/rlark/apps/rlark/pkg/gateway/storage"
	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
)

// Provider 定义存储提供商信息.
type Provider struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// listProvider 列出支持的存储提供商. 目录由 storage.Providers 单一维护,
// 与创建/更新时的 provider 校验共用同一份数据, 避免客户端提交 rclone 无法
// 识别的取值.
func (g *Gateway) listProvider(c *gin.Context) {
	providers := make([]Provider, 0, len(storage.Providers))
	for _, provider := range storage.Providers {
		providers = append(providers, Provider{Name: provider.DisplayName, Value: provider.Value})
	}

	c.JSON(http.StatusOK, gin.H{
		"data":    providers,
		"success": true,
	})
}

// --- Storage class file operation handlers ---

func (g *Gateway) invalidateStorageClients(names ...string) {
	g.storageClientsMu.Lock()
	defer g.storageClientsMu.Unlock()
	for _, name := range names {
		delete(g.storageClients, name)
	}
}

// getStorageClient resolves the storage.Client from the management-plane
// StorageClass declaration rather than reading data-plane resources.
func (g *Gateway) getStorageClient(ctx context.Context, name string) (*storage.Client, error) {
	cacheKey := name
	g.storageClientsMu.RLock()
	if client, ok := g.storageClients[cacheKey]; ok {
		g.storageClientsMu.RUnlock()
		return client, nil
	}
	g.storageClientsMu.RUnlock()

	class, err := storageconfig.ClassByName(ctx, g.rawClient, g.managementNamespace(), name)
	if err != nil {
		return nil, fmt.Errorf("get storage class declaration: %w", err)
	}
	if class.Stored.Type != storageref.TypeS3 {
		return nil, errStorageBrowsingUnsupported
	}
	client, err := storageconfig.NewBucketClient(class.Stored)
	if err != nil {
		return nil, err
	}
	g.storageClientsMu.Lock()
	g.storageClients[cacheKey] = client
	g.storageClientsMu.Unlock()
	return client, nil
}

// listStorageClassFiles handles GET /api/v1/storage/storageclass/:name/list
// with query parameters: prefix, delimiter, marker, maxKeys.
func (g *Gateway) listStorageClassFiles(c *gin.Context) {
	name := c.Param("name")

	client, err := g.getStorageClient(c.Request.Context(), name)
	if err != nil {
		respondStorageClientError(c, err)
		return
	}

	prefix := c.Query("prefix")
	delimiter := c.Query("delimiter")
	marker := c.Query("marker")
	maxKeysStr := c.Query("maxKeys")

	// Default to "/" so folders are grouped as common prefixes. Callers that
	// want a flat listing can explicitly pass an empty delimiter.
	if _, ok := c.GetQuery("delimiter"); !ok {
		delimiter = "/"
	}

	var maxKeys int
	if maxKeysStr != "" {
		if mk, err := strconv.Atoi(maxKeysStr); err == nil {
			maxKeys = mk
		}
	}

	options := &storage.ListOptions{
		Prefix:    prefix,
		MaxKeys:   maxKeys,
		Delimiter: delimiter,
		Marker:    marker,
	}

	result, err := client.ListObjectsWithDelimiter(options)
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeUpstreamUnavailable, err.Error())
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"objects":         result.Objects,
		"common_prefixes": result.CommonPrefixes,
		"is_truncated":    result.IsTruncated,
		"next_marker":     result.NextMarker,
		"max_keys":        result.MaxKeys,
	})
}

// uploadStorageClassFile handles POST /api/v1/storage/storageclass/:name/upload.
func (g *Gateway) uploadStorageClassFile(c *gin.Context) {
	name := c.Param("name")

	client, err := g.getStorageClient(c.Request.Context(), name)
	if err != nil {
		respondStorageClientError(c, err)
		return
	}

	file, header, err := c.Request.FormFile("file")
	if err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, "No file uploaded")
		return
	}
	defer utils.CloseIO(file)

	objectKey, err := client.UploadFileFromMultipart(header)
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeUpstreamUnavailable, err.Error())
		return
	}

	c.JSON(http.StatusOK, gin.H{"key": objectKey})
}

// getStorageClassObject handles GET /api/v1/storage/storageclass/:name/object/*key
// It returns a presigned URL for downloading the object.
func (g *Gateway) getStorageClassObject(c *gin.Context) {
	name := c.Param("name")
	// gin's *key catch-all includes the leading slash; strip it so the object
	// key doesn't start with "/", which would produce a "//" in the presigned
	// URL path. Browsers/HTTP clients normalize "//" to "/", breaking the
	// signature and causing SignatureDoesNotMatch from OSS.
	key := strings.TrimPrefix(c.Param("key"), "/")
	if key == "" {
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "object key is required")
		return
	}

	client, err := g.getStorageClient(c.Request.Context(), name)
	if err != nil {
		respondStorageClientError(c, err)
		return
	}

	expireStr := c.Query("expire")
	var expireSeconds int64 = 3600
	if expireStr != "" {
		if exp, err := strconv.ParseInt(expireStr, 10, 64); err == nil {
			expireSeconds = exp
		}
	}

	url, err := client.GetObjectURL(key, expireSeconds)
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeUpstreamUnavailable, err.Error())
		return
	}

	c.JSON(http.StatusOK, gin.H{"url": url})
}

// deleteStorageClassObject handles DELETE /api/v1/storage/storageclass/:name/object/*key.
func (g *Gateway) deleteStorageClassObject(c *gin.Context) {
	name := c.Param("name")
	key := strings.TrimPrefix(c.Param("key"), "/")
	if key == "" {
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "object key is required")
		return
	}

	client, err := g.getStorageClient(c.Request.Context(), name)
	if err != nil {
		respondStorageClientError(c, err)
		return
	}

	err = client.DeleteObject(key)
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeUpstreamUnavailable, err.Error())
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "Object deleted successfully"})
}
