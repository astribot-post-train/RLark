package containernode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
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
	cfg       Config
	client    kubernetes.Interface
	apiServer string
	mu        sync.Mutex
	tokens    map[string]token // "<pod uid>/<volume>/<path>"
}

type token struct {
	value     string
	refreshAt time.Time
}

type file struct {
	data []byte
	mode os.FileMode
}

func newVolumes(cfg Config, c *cluster) *volumes {
	return &volumes{cfg: cfg, client: c.client, apiServer: c.apiServer, tokens: map[string]token{}}
}

// mount prepares every volume of pod and returns volume name -> host path (a
// file for file hostPaths). A PVC not yet bound is an error the caller retries.
func (v *volumes) mount(ctx context.Context, pod *corev1.Pod) (map[string]string, error) {
	paths := map[string]string{}
	for _, vol := range pod.Spec.Volumes {
		dir := filepath.Join(v.cfg.WorkDirectory, "pods", string(pod.UID), "volumes", vol.Name)
		switch {
		case vol.EmptyDir != nil:
			if vol.EmptyDir.Medium == corev1.StorageMediumMemory {
				// Short: proot moves a Unix socket whose translated path passes 108
				// bytes to one file per proot, where a second such socket (Ray's
				// raylet and object store under /dev/shm) takes the first's place.
				dir = filepath.Join(v.cfg.MemoryDirectory, string(pod.UID)[:min(8, len(pod.UID))], vol.Name)
			}
			if err := os.MkdirAll(dir, 0o777); err != nil {
				return nil, err
			}
			if err := os.Chmod(dir, 0o777); err != nil { // as the kubelet: any user may write
				return nil, err
			}
		case vol.HostPath != nil:
			dir = vol.HostPath.Path
			var err error
			switch ptr.Deref(vol.HostPath.Type, corev1.HostPathUnset) {
			case corev1.HostPathUnset:
				// As containerd: a missing source becomes a directory (the
				// registry-trust DaemonSet mounts /var/lib/kubelet, which a container lacks).
				if _, err = os.Stat(dir); os.IsNotExist(err) {
					err = os.MkdirAll(dir, 0o755)
				}
			case corev1.HostPathDirectoryOrCreate:
				err = os.MkdirAll(dir, 0o755)
			case corev1.HostPathFileOrCreate:
				if err = os.MkdirAll(filepath.Dir(dir), 0o755); err == nil {
					var f *os.File
					if f, err = os.OpenFile(dir, os.O_CREATE, 0o644); err == nil {
						err = f.Close()
					}
				}
			default:
				_, err = os.Stat(dir)
			}
			if err != nil {
				return nil, fmt.Errorf("volume %s: %w", vol.Name, err)
			}
		case vol.Secret != nil, vol.ConfigMap != nil, vol.DownwardAPI != nil, vol.Projected != nil:
			if err := v.render(ctx, pod, vol, dir); err != nil {
				return nil, err
			}
		case vol.PersistentVolumeClaim != nil, vol.Ephemeral != nil:
			claim := pod.Name + "-" + vol.Name // the ephemeral volume controller's name
			if vol.PersistentVolumeClaim != nil {
				claim = vol.PersistentVolumeClaim.ClaimName
			}
			pvc, err := v.client.CoreV1().PersistentVolumeClaims(pod.Namespace).Get(ctx, claim, metav1.GetOptions{})
			if err != nil {
				return nil, fmt.Errorf("volume %s: %w", vol.Name, err)
			}
			if pvc.Status.Phase != corev1.ClaimBound {
				return nil, fmt.Errorf("volume %s: claim %s is %s, not Bound", vol.Name, claim, pvc.Status.Phase)
			}
			pv, err := v.client.CoreV1().PersistentVolumes().Get(ctx, pvc.Spec.VolumeName, metav1.GetOptions{})
			if err != nil {
				return nil, fmt.Errorf("volume %s: %w", vol.Name, err)
			}
			// No CSI here: a class is served by the local directory that holds
			// the same data as the class's storage on the cluster's other nodes.
			local, ok := v.cfg.StorageClasses[pv.Spec.StorageClassName]
			if !ok {
				return nil, fmt.Errorf("volume %s: storage class %q has no local directory on this node", vol.Name, pv.Spec.StorageClassName)
			}
			dir = local
		default:
			return nil, fmt.Errorf("volume %s: unsupported volume source", vol.Name)
		}
		paths[vol.Name] = dir
	}
	return paths, nil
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
		if vol.Secret != nil || vol.ConfigMap != nil || vol.DownwardAPI != nil || vol.Projected != nil {
			dir := filepath.Join(v.cfg.WorkDirectory, "pods", string(pod.UID), "volumes", vol.Name)
			errs = append(errs, v.render(ctx, pod, vol, dir))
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
	return os.RemoveAll(filepath.Join(v.cfg.MemoryDirectory, string(pod)[:min(8, len(pod))]))
}

// render writes a secret, configMap, downwardAPI or projected volume. The
// first three are treated as a projected volume of one source.
func (v *volumes) render(ctx context.Context, pod *corev1.Pod, vol corev1.Volume, dir string) error {
	var sources []corev1.VolumeProjection
	var defaultMode *int32
	switch {
	case vol.Secret != nil:
		sources = []corev1.VolumeProjection{{Secret: &corev1.SecretProjection{
			LocalObjectReference: corev1.LocalObjectReference{Name: vol.Secret.SecretName}, Items: vol.Secret.Items, Optional: vol.Secret.Optional}}}
		defaultMode = vol.Secret.DefaultMode
	case vol.ConfigMap != nil:
		sources = []corev1.VolumeProjection{{ConfigMap: &corev1.ConfigMapProjection{
			LocalObjectReference: vol.ConfigMap.LocalObjectReference, Items: vol.ConfigMap.Items, Optional: vol.ConfigMap.Optional}}}
		defaultMode = vol.ConfigMap.DefaultMode
	case vol.DownwardAPI != nil:
		sources = []corev1.VolumeProjection{{DownwardAPI: &corev1.DownwardAPIProjection{Items: vol.DownwardAPI.Items}}}
		defaultMode = vol.DownwardAPI.DefaultMode
	default:
		sources = vol.Projected.Sources
		defaultMode = vol.Projected.DefaultMode
	}
	mode := os.FileMode(ptr.Deref(defaultMode, 0o644))
	files := map[string]file{}
	for _, source := range sources {
		var data map[string][]byte
		var items []corev1.KeyToPath
		var optional bool
		var err error
		switch {
		case source.Secret != nil:
			optional = ptr.Deref(source.Secret.Optional, false)
			items = source.Secret.Items
			data, err = v.data(ctx, pod.Namespace, true, source.Secret.Name, optional)
		case source.ConfigMap != nil:
			optional = ptr.Deref(source.ConfigMap.Optional, false)
			items = source.ConfigMap.Items
			data, err = v.data(ctx, pod.Namespace, false, source.ConfigMap.Name, optional)
		case source.DownwardAPI != nil:
			for _, item := range source.DownwardAPI.Items {
				value := "0" // resourceFieldRef: no resource accounting under proot
				if item.FieldRef != nil {
					if value, err = fieldValue(pod, item.FieldRef.FieldPath, ""); err != nil {
						return fmt.Errorf("volume %s: %w", vol.Name, err)
					}
				}
				files[item.Path] = file{[]byte(value), os.FileMode(ptr.Deref(item.Mode, int32(mode)))}
			}
			continue
		case source.ServiceAccountToken != nil:
			value, err := v.token(ctx, pod, vol.Name, source.ServiceAccountToken)
			if err != nil {
				return fmt.Errorf("volume %s: %w", vol.Name, err)
			}
			files[source.ServiceAccountToken.Path] = file{[]byte(value), mode}
			continue
		default:
			return fmt.Errorf("volume %s: unsupported projected source", vol.Name)
		}
		if err != nil {
			return fmt.Errorf("volume %s: %w", vol.Name, err)
		}
		if len(items) == 0 {
			for key, value := range data {
				files[key] = file{value, mode}
			}
		}
		for _, item := range items {
			value, ok := data[item.Key]
			if !ok && !optional {
				return fmt.Errorf("volume %s: key %q not found", vol.Name, item.Key)
			}
			if ok {
				files[item.Path] = file{value, os.FileMode(ptr.Deref(item.Mode, int32(mode)))}
			}
		}
	}
	return writeAtomic(dir, files)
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
		ExpirationSeconds: ptr.To(ptr.Deref(source.ExpirationSeconds, 3600)),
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

// data reads a Secret's or ConfigMap's keys; a missing optional one is empty.
func (v *volumes) data(ctx context.Context, namespace string, secret bool, name string, optional bool) (map[string][]byte, error) {
	if secret {
		s, err := v.client.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) && optional {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return s.Data, nil
	}
	c, err := v.client.CoreV1().ConfigMaps(namespace).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) && optional {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	data := map[string][]byte{}
	for key, value := range c.Data {
		data[key] = []byte(value)
	}
	for key, value := range c.BinaryData {
		data[key] = value
	}
	return data, nil
}

// writeAtomic is the kubelet's atomic writer: files go to a new version
// directory, "..data" is switched to it by one rename, and every top-level
// name is a symlink through "..data", so a reader never sees a mix of versions.
// The version is named after the content, so an unchanged volume is not rewritten.
func writeAtomic(dir string, files map[string]file) error {
	paths := slices.Sorted(maps.Keys(files))
	sum := sha256.New()
	for _, path := range paths {
		fmt.Fprintf(sum, "%s\x00%o\x00%d\x00", path, files[path].mode, len(files[path].data))
		sum.Write(files[path].data)
	}
	version := "..v" + hex.EncodeToString(sum.Sum(nil))[:16]
	if target, _ := os.Readlink(filepath.Join(dir, "..data")); target == version {
		return nil
	}
	if err := os.RemoveAll(filepath.Join(dir, version)); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(dir, version), 0o755); err != nil {
		return err
	}
	top := map[string]bool{}
	for _, path := range paths {
		full := filepath.Join(dir, version, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(full, files[path].data, files[path].mode); err != nil {
			return err
		}
		if err := os.Chmod(full, files[path].mode); err != nil { // WriteFile's mode is cut by the umask
			return err
		}
		top[strings.Split(path, "/")[0]] = true
	}
	os.Remove(filepath.Join(dir, "..data_tmp"))
	if err := os.Symlink(version, filepath.Join(dir, "..data_tmp")); err != nil {
		return err
	}
	if err := os.Rename(filepath.Join(dir, "..data_tmp"), filepath.Join(dir, "..data")); err != nil {
		return err
	}
	for name := range top {
		if _, err := os.Lstat(filepath.Join(dir, name)); os.IsNotExist(err) {
			if err := os.Symlink(filepath.Join("..data", name), filepath.Join(dir, name)); err != nil {
				return err
			}
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if name := entry.Name(); name != "..data" && name != version && !top[name] {
			if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
				return err
			}
		}
	}
	return nil
}

// environment is the container's environment as a container runtime would
// assemble it: the image's, then HOSTNAME, then the container's own variables
// (Kubernetes service, envFrom, env), which alone take part in $(VAR) expansion:
// scope is them, for expanding the command and args too.
func (v *volumes) environment(ctx context.Context, pod *corev1.Pod, c *corev1.Container, img image, address string) (env []string, scope map[string]string, err error) {
	values := map[string]string{}
	var order []string
	set := func(name, value string) {
		if _, ok := values[name]; !ok {
			order = append(order, name)
		}
		values[name] = value
	}
	for _, entry := range img.Config.Env {
		name, value, _ := strings.Cut(entry, "=")
		set(name, value)
	}
	hostname, err := os.Hostname()
	if err != nil {
		return nil, nil, err
	}
	set("HOSTNAME", hostname)

	// There is no kube-proxy here, so in-cluster clients go to the apiserver
	// the node itself uses instead of the service's cluster IP.
	host, port, err := net.SplitHostPort(v.apiServer)
	if err != nil {
		return nil, nil, err
	}
	scope = map[string]string{"KUBERNETES_SERVICE_HOST": host, "KUBERNETES_SERVICE_PORT": port}
	set("KUBERNETES_SERVICE_HOST", host)
	set("KUBERNETES_SERVICE_PORT", port)
	for _, from := range c.EnvFrom {
		var data map[string][]byte
		var err error
		if from.SecretRef != nil {
			data, err = v.data(ctx, pod.Namespace, true, from.SecretRef.Name, ptr.Deref(from.SecretRef.Optional, false))
		} else {
			data, err = v.data(ctx, pod.Namespace, false, from.ConfigMapRef.Name, ptr.Deref(from.ConfigMapRef.Optional, false))
		}
		if err != nil {
			return nil, nil, err
		}
		for key, value := range data {
			scope[from.Prefix+key] = string(value)
			set(from.Prefix+key, string(value))
		}
	}
	for _, e := range c.Env {
		value := expand(e.Value, scope)
		if from := e.ValueFrom; from != nil {
			var err error
			switch {
			case from.FieldRef != nil:
				value, err = fieldValue(pod, from.FieldRef.FieldPath, address)
			case from.SecretKeyRef != nil, from.ConfigMapKeyRef != nil:
				secret := from.SecretKeyRef != nil
				name, key, optional := "", "", false
				if secret {
					name, key, optional = from.SecretKeyRef.Name, from.SecretKeyRef.Key, ptr.Deref(from.SecretKeyRef.Optional, false)
				} else {
					name, key, optional = from.ConfigMapKeyRef.Name, from.ConfigMapKeyRef.Key, ptr.Deref(from.ConfigMapKeyRef.Optional, false)
				}
				var data map[string][]byte
				data, err = v.data(ctx, pod.Namespace, secret, name, optional)
				found, ok := data[key]
				switch {
				case err != nil:
				case !ok && optional:
					continue // optional and absent: the variable is not set
				case !ok:
					err = fmt.Errorf("key %q not found in %s", key, name)
				}
				value = string(found)
			default:
				value = "0" // resourceFieldRef: no resource accounting under proot
			}
			if err != nil {
				return nil, nil, fmt.Errorf("env %s: %w", e.Name, err)
			}
		}
		scope[e.Name] = value
		set(e.Name, value)
	}
	for _, name := range order {
		env = append(env, name+"="+values[name])
	}
	return env, scope, nil
}

// fieldValue resolves a downward API field path. Every pod shares the
// machine's network, so its IP is the node's address.
func fieldValue(pod *corev1.Pod, path, address string) (string, error) {
	if key, ok := strings.CutPrefix(path, "metadata.labels['"); ok {
		return pod.Labels[strings.TrimSuffix(key, "']")], nil
	}
	if key, ok := strings.CutPrefix(path, "metadata.annotations['"); ok {
		return pod.Annotations[strings.TrimSuffix(key, "']")], nil
	}
	switch path {
	case "metadata.name":
		return pod.Name, nil
	case "metadata.namespace":
		return pod.Namespace, nil
	case "metadata.uid":
		return string(pod.UID), nil
	case "metadata.labels", "metadata.annotations":
		m := pod.Labels
		if path == "metadata.annotations" {
			m = pod.Annotations
		}
		var b strings.Builder
		for _, key := range slices.Sorted(maps.Keys(m)) {
			fmt.Fprintf(&b, "%s=%q\n", key, m[key])
		}
		return b.String(), nil
	case "spec.nodeName":
		return pod.Spec.NodeName, nil
	case "spec.serviceAccountName":
		return pod.Spec.ServiceAccountName, nil
	case "status.hostIP", "status.hostIPs", "status.podIP", "status.podIPs":
		return address, nil
	}
	return "", fmt.Errorf("unsupported field path %q", path)
}

// expand is Kubernetes' $(VAR) expansion: a defined name is replaced, an
// undefined reference is kept as written, and $$ escapes a literal $.
func expand(s string, env map[string]string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '$' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		switch s[i+1] {
		case '$':
			b.WriteByte('$')
			i++
		case '(':
			end := strings.IndexByte(s[i+2:], ')')
			if end < 0 {
				b.WriteString(s[i:])
				return b.String()
			}
			reference := s[i : i+3+end]
			if value, ok := env[s[i+2:i+2+end]]; ok {
				b.WriteString(value)
			} else {
				b.WriteString(reference)
			}
			i += 2 + end
		default:
			b.WriteByte('$')
		}
	}
	return b.String()
}
