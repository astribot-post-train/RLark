package containernode

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/utils/ptr"
)

// volumes turns a pod's volumes into host directories that proot binds into
// its containers. Without mounts every volume is a plain directory: rendered
// ones (secret, configMap, projected, downwardAPI) are written here, the
// others are directories that already hold the data.
type volumes struct {
	cfg    Config
	client kubernetes.Interface
	mu     sync.Mutex
	tokens map[string]token // "<pod uid>/<volume>/<path>"
}

type token struct {
	value     string
	refreshAt time.Time
}

func newVolumes(cfg Config, c *cluster) *volumes {
	return &volumes{cfg: cfg, client: c.client, tokens: map[string]token{}}
}

// mount prepares every volume of pod and returns volume name -> host path (a
// file for file hostPaths). A PVC not yet bound is an error the caller retries.
func (v *volumes) mount(ctx context.Context, pod *corev1.Pod) (map[string]string, error) {
	paths := map[string]string{}
	for _, vol := range pod.Spec.Volumes {
		path, err := v.prepare(ctx, pod, vol)
		if err != nil {
			return nil, fmt.Errorf("volume %s: %w", vol.Name, err)
		}
		paths[vol.Name] = path
	}
	return paths, nil
}

// prepare makes the host path of one volume and returns it.
func (v *volumes) prepare(ctx context.Context, pod *corev1.Pod, vol corev1.Volume) (string, error) {
	switch {
	case vol.EmptyDir != nil:
		dir := v.directory(pod.UID, vol.Name)
		if vol.EmptyDir.Medium == corev1.StorageMediumMemory {
			dir = filepath.Join(v.memoryDirectory(pod.UID), vol.Name)
		}
		if err := os.MkdirAll(dir, 0o777); err != nil {
			return "", err
		}
		return dir, os.Chmod(dir, 0o777) // as the kubelet: any user may write
	case vol.HostPath != nil:
		return vol.HostPath.Path, prepareHostPath(vol.HostPath)
	case isRendered(vol):
		dir := v.directory(pod.UID, vol.Name)
		return dir, v.render(ctx, pod, vol, dir)
	case vol.PersistentVolumeClaim != nil:
		return v.claimDirectory(ctx, pod.Namespace, vol.PersistentVolumeClaim.ClaimName)
	case vol.Ephemeral != nil:
		return v.claimDirectory(ctx, pod.Namespace, pod.Name+"-"+vol.Name) // the ephemeral volume controller's name
	}
	return "", errors.New("unsupported volume source")
}

func (v *volumes) directory(pod types.UID, volume string) string {
	return filepath.Join(v.cfg.WorkDirectory, "pods", string(pod), "volumes", volume)
}

// memoryDirectory holds a pod's volumes of medium Memory. Its path is short:
// proot moves a Unix socket whose translated path passes 108 bytes to one file
// per proot, where a second such socket (Ray's raylet and object store under
// /dev/shm) takes the first's place. What an earlier run left is removed by the
// name found on disk, which may be shorter than a UID.
func (v *volumes) memoryDirectory(pod types.UID) string {
	return filepath.Join(v.cfg.MemoryDirectory, string(pod)[:min(8, len(pod))])
}

// prepareHostPath checks a hostPath volume's source, or makes it where its type says so.
func prepareHostPath(source *corev1.HostPathVolumeSource) error {
	path := source.Path
	switch ptr.Deref(source.Type, corev1.HostPathUnset) {
	case corev1.HostPathUnset:
		// As containerd: a missing source becomes a directory (the
		// registry-trust DaemonSet mounts /var/lib/kubelet, which a container lacks).
		_, err := os.Stat(path)
		if os.IsNotExist(err) {
			return os.MkdirAll(path, 0o755)
		}
		return err
	case corev1.HostPathDirectoryOrCreate:
		return os.MkdirAll(path, 0o755)
	case corev1.HostPathFileOrCreate:
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		f, err := os.OpenFile(path, os.O_CREATE, 0o644)
		if err != nil {
			return err
		}
		return f.Close()
	}
	_, err := os.Stat(path)
	return err
}

// claimDirectory is the directory of a bound claim's volume. No CSI here: a
// class is served by the local directory that holds the same data as the
// class's storage on the cluster's other nodes.
func (v *volumes) claimDirectory(ctx context.Context, namespace, claim string) (string, error) {
	pvc, err := v.client.CoreV1().PersistentVolumeClaims(namespace).Get(ctx, claim, metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	if pvc.Status.Phase != corev1.ClaimBound {
		return "", fmt.Errorf("claim %s is %s, not Bound", claim, pvc.Status.Phase)
	}
	pv, err := v.client.CoreV1().PersistentVolumes().Get(ctx, pvc.Spec.VolumeName, metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	local, ok := v.cfg.StorageClasses[pv.Spec.StorageClassName]
	if !ok {
		return "", fmt.Errorf("storage class %q has no local directory on this node", pv.Spec.StorageClassName)
	}
	return local, nil
}

// mountSource is the host path a volumeMount binds: its volume, or the subPath
// inside it, created as a directory when missing (as the kubelet does).
func mountSource(paths map[string]string, m corev1.VolumeMount) (string, error) {
	path := filepath.Join(paths[m.Name], m.SubPath)
	if m.SubPath == "" {
		return path, nil
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return path, os.MkdirAll(path, 0o755)
	}
	return path, nil
}

// refresh rewrites the rendered volumes, so changed Secrets, ConfigMaps and
// labels reach running containers and bound tokens are renewed in time. A
// volume whose source is gone does not keep the others from being rewritten.
func (v *volumes) refresh(ctx context.Context, pod *corev1.Pod) error {
	var errs []error
	for _, vol := range pod.Spec.Volumes {
		if !isRendered(vol) {
			continue
		}
		if err := v.render(ctx, pod, vol, v.directory(pod.UID, vol.Name)); err != nil {
			errs = append(errs, fmt.Errorf("volume %s: %w", vol.Name, err))
		}
	}
	return errors.Join(errs...)
}

func (v *volumes) remove(pod types.UID) error {
	v.mu.Lock()
	for key := range v.tokens {
		if strings.HasPrefix(key, string(pod)+"/") {
			delete(v.tokens, key)
		}
	}
	v.mu.Unlock()
	// The rest is under <work>/pods/<uid>, which the callers remove whole.
	return os.RemoveAll(v.memoryDirectory(pod))
}

// isRendered reports whether the node writes the volume's files itself.
func isRendered(vol corev1.Volume) bool {
	return vol.Secret != nil || vol.ConfigMap != nil || vol.DownwardAPI != nil || vol.Projected != nil
}

// render writes a secret, configMap, downwardAPI or projected volume.
func (v *volumes) render(ctx context.Context, pod *corev1.Pod, vol corev1.Volume, dir string) error {
	sources, mode := projections(vol)
	files := map[string]file{}
	for _, source := range sources {
		projected, err := v.project(ctx, pod, vol.Name, source, mode)
		if err != nil {
			return err
		}
		maps.Copy(files, projected)
	}
	return writeAtomic(dir, files)
}

// projections is a rendered volume as the sources of a projected one, with the
// mode of the files that name none.
func projections(vol corev1.Volume) ([]corev1.VolumeProjection, int32) {
	switch {
	case vol.Secret != nil:
		return []corev1.VolumeProjection{{Secret: &corev1.SecretProjection{LocalObjectReference: corev1.LocalObjectReference{Name: vol.Secret.SecretName},
			Items: vol.Secret.Items, Optional: vol.Secret.Optional}}}, *vol.Secret.DefaultMode
	case vol.ConfigMap != nil:
		return []corev1.VolumeProjection{{ConfigMap: &corev1.ConfigMapProjection{LocalObjectReference: vol.ConfigMap.LocalObjectReference,
			Items: vol.ConfigMap.Items, Optional: vol.ConfigMap.Optional}}}, *vol.ConfigMap.DefaultMode
	case vol.DownwardAPI != nil:
		return []corev1.VolumeProjection{{DownwardAPI: &corev1.DownwardAPIProjection{Items: vol.DownwardAPI.Items}}}, *vol.DownwardAPI.DefaultMode
	}
	return vol.Projected.Sources, *vol.Projected.DefaultMode
}

// project is the files of one source by their path in the volume.
func (v *volumes) project(ctx context.Context, pod *corev1.Pod, volume string, source corev1.VolumeProjection, mode int32) (map[string]file, error) {
	switch {
	case source.Secret != nil:
		return v.keyFiles(ctx, pod, keySource{readSecret, source.Secret.Name, source.Secret.Optional}, source.Secret.Items, mode)
	case source.ConfigMap != nil:
		return v.keyFiles(ctx, pod, keySource{readConfigMap, source.ConfigMap.Name, source.ConfigMap.Optional}, source.ConfigMap.Items, mode)
	case source.DownwardAPI != nil:
		files := map[string]file{}
		for _, item := range source.DownwardAPI.Items {
			value := noResourceValue
			if item.FieldRef != nil {
				var err error
				if value, err = fieldValue(pod, item.FieldRef.FieldPath, ""); err != nil {
					return nil, err
				}
			}
			files[item.Path] = file{[]byte(value), os.FileMode(ptr.Deref(item.Mode, mode))}
		}
		return files, nil
	case source.ServiceAccountToken != nil:
		value, err := v.token(ctx, pod, volume, source.ServiceAccountToken)
		return map[string]file{source.ServiceAccountToken.Path: {[]byte(value), os.FileMode(mode)}}, err
	}
	return nil, errors.New("unsupported projected source")
}

// keyFiles is a file per key of a Secret or ConfigMap, or per item when items are named.
func (v *volumes) keyFiles(ctx context.Context, pod *corev1.Pod, source keySource, items []corev1.KeyToPath, mode int32) (map[string]file, error) {
	data, err := source.keys(ctx, v.client, pod)
	if err != nil {
		return nil, err
	}
	files := map[string]file{}
	if len(items) == 0 {
		for key, value := range data {
			files[key] = file{value, os.FileMode(mode)}
		}
	}
	for _, item := range items {
		value, ok := data[item.Key]
		if ok {
			files[item.Path] = file{value, os.FileMode(ptr.Deref(item.Mode, mode))}
		} else if !ptr.Deref(source.optional, false) {
			return nil, fmt.Errorf("key %q not found", item.Key)
		}
	}
	return files, nil
}

// token returns a TokenRequest token bound to the pod, renewed once 80% of
// its lifetime has passed (the kubelet's rule), so readers never see one expire.
func (v *volumes) token(ctx context.Context, pod *corev1.Pod, volume string, source *corev1.ServiceAccountTokenProjection) (string, error) {
	key := string(pod.UID) + "/" + volume + "/" + source.Path
	v.mu.Lock()
	cached, ok := v.tokens[key]
	v.mu.Unlock()
	now := time.Now()
	if ok && now.Before(cached.refreshAt) {
		return cached.value, nil
	}
	request := &authenticationv1.TokenRequest{Spec: authenticationv1.TokenRequestSpec{
		ExpirationSeconds: source.ExpirationSeconds,
		BoundObjectRef:    &authenticationv1.BoundObjectReference{Kind: "Pod", APIVersion: "v1", Name: pod.Name, UID: pod.UID},
	}}
	if source.Audience != "" {
		request.Spec.Audiences = []string{source.Audience}
	}
	answer, err := v.client.CoreV1().ServiceAccounts(pod.Namespace).CreateToken(ctx, pod.Spec.ServiceAccountName, request, metav1.CreateOptions{})
	if err != nil {
		return "", err
	}
	lifetime := answer.Status.ExpirationTimestamp.Sub(now)
	v.mu.Lock()
	v.tokens[key] = token{answer.Status.Token, now.Add(lifetime * 8 / 10)}
	v.mu.Unlock()
	return answer.Status.Token, nil
}
