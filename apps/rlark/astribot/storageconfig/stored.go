package storageconfig

const (
	DescriptionAnnotation = "rlark.io/description"
	NameAnnotation        = "rlark.io/name"
	ReplicationLabel      = "rlark.io/storageclass-replication"
	DeliveryLabel         = "rlark.io/storageclass-delivery"
	// EndpointLabel marks an endpoint declaration; its value is the storage's id.
	EndpointLabel = "rlark.io/storageclass-endpoint"
	// ProfileAnnotation names the mount profile of a delivered StorageClass.
	ProfileAnnotation = "rlark.io/storage-profile"
)

// ReplicationName identifies the primary declaration of a storage.
func ReplicationName(id string) string { return id + "-replication" }

// DeliveryName identifies the declaration delivered to the member cluster.
func DeliveryName(id string) string { return id + "-delivery" }

// storageEndpointSecretName identifies the declaration for a cluster with an endpoint of its own.
func storageEndpointSecretName(id, cluster string) string { return id + "-at-" + cluster }

// S3Connection is how an S3 storage's bucket is reached, as a request gives it
// and its declaration keeps it. It holds the access key.
type S3Connection struct {
	Provider        string `json:"provider"`
	Endpoint        string `json:"endpoint"`
	AccessKeyID     string `json:"access_key_id"`
	AccessKeySecret string `json:"access_key_secret"`
	Bucket          string `json:"bucket"`
	Region          string `json:"region"`
	PathStyle       bool   `json:"path_style"`
}

// MountSettings is how a storage is mounted, as a request asks for it, its
// declaration keeps it and its view shows it. It holds no secret. Which fields
// are set depends on the storage's type.
type MountSettings struct {
	// S3
	MountEndpoint string `json:"mount_endpoint,omitempty"`
	Prefix        string `json:"prefix,omitempty"`
	VFSCacheMode  string `json:"vfs_cache_mode,omitempty"`
	MountProfile  string `json:"mount_profile,omitempty"`

	// SMB, and the relay's share of a host-path storage
	Host     string `json:"host,omitempty"`
	Share    string `json:"share,omitempty"`
	Username string `json:"username,omitempty"`
	Domain   string `json:"domain,omitempty"`

	// Path and FSType describe a host-path storage: the directory the nodes
	// that have the storage have mounted, and the type of the file system it
	// must be on. Which nodes have it the driver's node plugin finds out.
	Path   string `json:"path,omitempty"`
	FSType string `json:"fs_type,omitempty"`
}

// StoredClass is the versioned storage declaration persisted by the Gateway.
type StoredClass struct {
	Version     string   `json:"version"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Clusters    []string `json:"clusters"`
	S3Connection
	Type string `json:"type,omitempty"` // "s3", "smb" or "hostpath"
	MountSettings
	// ClusterMountEndpoints gives a cluster its own mount endpoint, for
	// example a cloud's internal address for the clusters in that cloud.
	ClusterMountEndpoints map[string]string `json:"cluster_mount_endpoints,omitempty"`
	MountOptions          []string          `json:"mount_options,omitempty"`
	SubPath               string            `json:"sub_path,omitempty"`
	Password              string            `json:"password,omitempty"`
}
