package gateway

import (
	"context"
	"encoding/base64"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/astribot/storageconfig"
	"github.com/rlinf/rlark/apps/rlark/pkg/configs"
	"github.com/rlinf/rlark/apps/rlark/pkg/distribution"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/kubernetes/fake"
)

func TestStorageMountPolicyRenderBackendAndRoundTrip(t *testing.T) {
	options := []string{"s3-chunk-size=64Mi", "s3-upload-concurrency=2", "low-level-retries=30"}
	s, err := storageconfig.NormalizeClass(storageconfig.ClassRequest{Name: "archive", Clusters: []string{"cloud"}, S3Connection: storageconfig.S3Connection{Provider: "Other", Endpoint: "https://s3.example.com", Bucket: "bucket", AccessKeySecret: "secret"}, MountSettings: storageconfig.MountSettings{MountProfile: "archive"}, MountOptions: &options})
	require.NoError(t, err)
	require.Equal(t, "off", s.VFSCacheMode)
	declaration, err := storageconfig.RenderReplication("default", "sc-0123456789abcdef", s)
	require.NoError(t, err)
	class, err := storageconfig.ClassFromSecret(declaration)
	require.NoError(t, err)
	decoded := class.Stored
	require.Equal(t, s, decoded)
	mount, err := storageconfig.ResolveS3MountOptions(s.MountProfile, s.VFSCacheMode, s.MountOptions)
	require.NoError(t, err)
	require.Equal(t, "64Mi", mount.Backend["chunk_size"])
	require.Equal(t, "2", mount.Backend["upload_concurrency"])
}

func TestStorageClassRemoteNameIsStable(t *testing.T) {
	archive, err := storageconfig.NormalizeClass(storageconfig.ClassRequest{
		Name: "archive", Clusters: []string{"cloud"},
		S3Connection:  storageconfig.S3Connection{Provider: "Other", Endpoint: "https://s3.example.com", Bucket: "bucket", AccessKeySecret: "archive-secret"},
		MountSettings: storageconfig.MountSettings{MountProfile: "archive"},
	})
	require.NoError(t, err)
	secret, err := storageconfig.RenderReplication("default", "sc-archive", archive)
	require.NoError(t, err)
	manifest := parseStorageClassObjects(t, secret)
	config := nestedString(t, manifest[0].Object, "stringData", "configData")
	require.Contains(t, config, "[s3]")
	require.Contains(t, config, "chunk_size = 32Mi")
	require.Equal(t, "s3", nestedString(t, manifest[1].Object, "parameters", "remote"))
}

func parseStorageClassObjects(t *testing.T, secret *v1.Secret) []*unstructured.Unstructured {
	t.Helper()
	replication, err := distribution.Parse(secret.Data)
	require.NoError(t, err)
	deliveryData := nestedData(t, replication.Objects[0])
	decode := func(value string) []byte {
		data, err := base64.StdEncoding.DecodeString(value)
		require.NoError(t, err)
		return data
	}
	delivery, err := distribution.Parse(map[string][]byte{
		"config": decode(deliveryData["config"]), "manifests": decode(deliveryData["manifests"]),
	})
	require.NoError(t, err)
	return delivery.Objects
}

func TestStorageClassCredentialsFromExistingStorage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	original := validateStorageClassCredentials
	validateStorageClassCredentials = func(context.Context, storageconfig.StoredClass) error { return nil }
	t.Cleanup(func() { validateStorageClassCredentials = original })
	g := &Gateway{config: Config{KubeClientConfig: configs.KubernetesClientConfig{Namespace: "management"}}, rawClient: fake.NewSimpleClientset()}
	router := gin.New()
	router.POST("/storage", g.createStorageClass)
	response := performJSONRequest(t, router, http.MethodPost, "/storage", map[string]any{"name": "archive", "clusters": []string{"cloud"}, "provider": "Other", "endpoint": "https://public.example.com", "region": "cn", "access_key_id": "access", "access_key_secret": "secret", "bucket": "bucket", "mount_profile": "archive"})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	response = performJSONRequest(t, router, http.MethodPost, "/storage", map[string]any{"name": "read", "clusters": []string{"cloud"}, "credentials_from": "archive", "bucket": "bucket", "prefix": "data", "mount_profile": "read"})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	class, err := storageconfig.ClassByName(context.Background(), g.rawClient, "management", "read")
	require.NoError(t, err)
	read := class.Stored
	require.Equal(t, []string{"https://public.example.com", "cn", "access", "secret", "data", "read"}, []string{read.Endpoint, read.Region, read.AccessKeyID, read.AccessKeySecret, read.Prefix, read.MountProfile})
	response = performJSONRequest(t, router, http.MethodPost, "/storage", map[string]any{"name": "other", "clusters": []string{"cloud"}, "credentials_from": "missing", "bucket": "bucket"})
	require.Equal(t, http.StatusNotFound, response.Code, response.Body.String())
}
