package storageconfig

// The StorageClasses of the storages rclone mounts, object storage and SMB: the
// remote each one reaches the storage through, and the class with its Secret.

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"text/template"

	v1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/rlinf/rlark/apps/rlark/astribot/storageref"
)

// rcloneSecret holds the remote as the class's mounts use it: with the
// backend options of its profile.
func rcloneSecret(class storageProfileClass, remote rcloneRemote) v1.Secret {
	config := remote.config
	for _, key := range slices.Sorted(maps.Keys(class.Backend)) {
		config += fmt.Sprintf("%s = %s\n", key, class.Backend[key])
	}
	return v1.Secret{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{Name: class.Secret, Namespace: metav1.NamespaceSystem, Labels: map[string]string{"controller": "rlark"}},
		StringData: map[string]string{"remote": remote.name, "remotePath": remote.path, "configData": config},
	}
}

func rcloneStorageClass(stored StoredClass, class storageProfileClass, remote rcloneRemote) storagev1.StorageClass {
	storageClass := newStorageClass(stored, class)
	storageClass.Provisioner = "rclone.csi.veloxpack.io"
	storageClass.VolumeBindingMode = ptr.To(storagev1.VolumeBindingImmediate)
	storageClass.AllowVolumeExpansion = ptr.To(true)
	storageClass.MountOptions = class.MountOptions
	storageClass.Parameters = map[string]string{
		"remote": remote.name, "remotePath": remote.path,
		"csi.storage.k8s.io/node-publish-secret-name":      class.Secret,
		"csi.storage.k8s.io/node-publish-secret-namespace": metav1.NamespaceSystem,
	}
	return storageClass
}

// rcloneRemote is the rclone remote a StorageClass mounts: its config
// section, remote name and path within the remote.
type rcloneRemote struct{ config, name, path string }

func renderRcloneRemote(stored StoredClass, mountEndpoint string) (rcloneRemote, error) {
	var config strings.Builder
	if stored.Type == storageref.TypeSMB {
		// rclone's smb backend only accepts an obscured password.
		pass, err := RcloneObscure(stored.Password)
		if err != nil {
			return rcloneRemote{}, fmt.Errorf("obscure smb password: %w", err)
		}
		data := struct{ Host, User, Pass, Domain string }{stored.Host, stored.Username, pass, stored.Domain}
		if err := smbRemoteTmpl.Execute(&config, data); err != nil {
			return rcloneRemote{}, fmt.Errorf("render secret config: %w", err)
		}
		return rcloneRemote{config.String(), "smb", smbRemotePath(stored)}, nil
	}
	// The remote is "s3" for every class: a StorageClass's parameters are
	// immutable, and the node plugin (astribot/csi-rclone-ks3) gives each
	// published volume its own remote, so classes never share one.
	request := struct {
		Provider, Endpoint, AccessKeyId, AccessKeySecret, Region string
		PathStyle                                                bool
	}{
		Provider: stored.Provider, Endpoint: mountEndpoint, AccessKeyId: stored.AccessKeyID, AccessKeySecret: stored.AccessKey,
		Region: stored.Region, PathStyle: stored.PathStyle,
	}
	if err := s3RemoteTmpl.Execute(&config, request); err != nil {
		return rcloneRemote{}, fmt.Errorf("render secret config: %w", err)
	}
	remotePath := stored.Bucket
	if stored.Prefix != "" {
		remotePath += "/" + stored.Prefix
	}
	return rcloneRemote{config.String(), "s3", remotePath}, nil
}

const s3RemoteTemplate = `
[s3]
type = s3
provider = {{ .Provider }}
endpoint = {{ .Endpoint }}
access_key_id = {{ .AccessKeyId }}
secret_access_key = {{ .AccessKeySecret }}
{{- if .Region }}
region = {{ .Region}}
{{- end }}
force_path_style = {{ .PathStyle }}
no_check_bucket = true
`

var s3RemoteTmpl = template.Must(template.New("s3-remote").Parse(s3RemoteTemplate))

// smbRemoteTemplate is the rclone config of an smb remote. Pass must already be in
// rclone's obscured form.
const smbRemoteTemplate = `
[smb]
type = smb
host = {{ .Host }}
user = {{ .User }}
pass = {{ .Pass }}
{{- if .Domain }}
domain = {{ .Domain }}
{{- end }}
`

var smbRemoteTmpl = template.Must(template.New("smb-remote").Parse(smbRemoteTemplate))

// smbRemotePath is the rclone path for an smb remote: "share" or "share/sub".
func smbRemotePath(stored StoredClass) string {
	if stored.SubPath == "" {
		return stored.Share
	}
	return stored.Share + "/" + stored.SubPath
}

// smbMountOptions are rclone VFS flags for the CSI mount. Writing a small file back takes many round trips, so on a
// share across the internet the rate is transfers over that time (at 44 ms, 0.8 s a file: 32 give 40 files a second),
// and each transfer is one SMB connection. buffer-size is memory per open file and per transfer.
var smbMountOptions = []string{"vfs-cache-mode=writes", "dir-cache-time=5m", "attr-timeout=1m", "poll-interval=5s", "vfs-write-back=1s", "vfs-cache-max-age=10m", "buffer-size=16M", "transfers=32", "checkers=8"}
