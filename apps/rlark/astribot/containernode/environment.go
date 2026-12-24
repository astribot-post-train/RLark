package containernode

import (
	"context"
	"fmt"
	"maps"
	"net"
	"os"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"
)

// noResourceValue is what a resourceFieldRef reads: there is no resource accounting under proot.
const noResourceValue = "0"

// variables is an environment, in the order its names were first set.
type variables struct {
	names  []string
	values map[string]string
}

func (v *variables) set(name, value string) {
	if _, ok := v.values[name]; !ok {
		v.names = append(v.names, name)
	}
	v.values[name] = value
}

// environment is the container's environment as a container runtime would
// assemble it: the image's, then HOSTNAME, then the container's own variables.
// scope is the last alone, which $(VAR) in the command and args expands from.
func (v *volumes) environment(ctx context.Context, pod *corev1.Pod, c *corev1.Container, img image, address string) (env []string, scope map[string]string, err error) {
	hostname, err := os.Hostname()
	if err != nil {
		return nil, nil, err
	}
	own, err := v.containerVariables(ctx, pod, c, address)
	if err != nil {
		return nil, nil, err
	}
	all := variables{values: map[string]string{}}
	for _, entry := range img.Config.Env {
		name, value, _ := strings.Cut(entry, "=")
		all.set(name, value)
	}
	all.set("HOSTNAME", hostname)
	for _, name := range own.names {
		all.set(name, own.values[name])
	}
	for _, name := range all.names {
		env = append(env, name+"="+all.values[name])
	}
	return env, own.values, nil
}

// containerVariables is what Kubernetes sets in a container: the service of
// the API server, envFrom and env, whose values may name the variables before them.
func (v *volumes) containerVariables(ctx context.Context, pod *corev1.Pod, c *corev1.Container, address string) (variables, error) {
	own := variables{values: map[string]string{}}
	// There is no kube-proxy here, so in-cluster clients go to the apiserver
	// the node itself uses instead of the service's cluster IP.
	host, port, err := net.SplitHostPort(v.apiServer)
	if err != nil {
		return own, err
	}
	own.set("KUBERNETES_SERVICE_HOST", host)
	own.set("KUBERNETES_SERVICE_PORT", port)
	for _, from := range c.EnvFrom {
		var data map[string][]byte
		if from.SecretRef != nil {
			data, err = v.secretData(ctx, pod.Namespace, from.SecretRef.Name, from.SecretRef.Optional)
		} else {
			data, err = v.configMapData(ctx, pod.Namespace, from.ConfigMapRef.Name, from.ConfigMapRef.Optional)
		}
		if err != nil {
			return own, err
		}
		for key, value := range data {
			own.set(from.Prefix+key, string(value))
		}
	}
	for _, e := range c.Env {
		if e.ValueFrom == nil {
			own.set(e.Name, expand(e.Value, own.values))
			continue
		}
		value, ok, err := v.valueFrom(ctx, pod, e.ValueFrom, address)
		if err != nil {
			return own, fmt.Errorf("env %s: %w", e.Name, err)
		}
		if ok {
			own.set(e.Name, value)
		}
	}
	return own, nil
}

// valueFrom reads a variable's source; ok is false when it is optional and absent.
func (v *volumes) valueFrom(ctx context.Context, pod *corev1.Pod, from *corev1.EnvVarSource, address string) (value string, ok bool, err error) {
	switch {
	case from.FieldRef != nil:
		value, err = fieldValue(pod, from.FieldRef.FieldPath, address)
		return value, true, err
	case from.SecretKeyRef != nil:
		ref := from.SecretKeyRef
		data, err := v.secretData(ctx, pod.Namespace, ref.Name, ref.Optional)
		if err != nil {
			return "", false, err
		}
		return keyValue(data, ref.Name, ref.Key, ref.Optional)
	case from.ConfigMapKeyRef != nil:
		ref := from.ConfigMapKeyRef
		data, err := v.configMapData(ctx, pod.Namespace, ref.Name, ref.Optional)
		if err != nil {
			return "", false, err
		}
		return keyValue(data, ref.Name, ref.Key, ref.Optional)
	}
	return noResourceValue, true, nil
}

func keyValue(data map[string][]byte, name, key string, optional *bool) (value string, ok bool, err error) {
	found, ok := data[key]
	if !ok && !ptr.Deref(optional, false) {
		return "", false, fmt.Errorf("key %q not found in %s", key, name)
	}
	return string(found), ok, nil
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
