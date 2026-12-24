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
	"k8s.io/client-go/kubernetes"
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
func environment(
	ctx context.Context, cluster *cluster, pod *corev1.Pod, c *corev1.Container, img image, address string,
) (env []string, scope map[string]string, err error) {
	hostname, err := os.Hostname()
	if err != nil {
		return nil, nil, err
	}
	own, err := containerVariables(ctx, cluster, pod, c, address)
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
func containerVariables(ctx context.Context, cluster *cluster, pod *corev1.Pod, c *corev1.Container, address string) (variables, error) {
	own := variables{values: map[string]string{}}
	// There is no kube-proxy here, so in-cluster clients go to the apiserver
	// the node itself uses instead of the service's cluster IP.
	host, port, err := net.SplitHostPort(cluster.apiServer)
	if err != nil {
		return own, err
	}
	own.set("KUBERNETES_SERVICE_HOST", host)
	own.set("KUBERNETES_SERVICE_PORT", port)
	for _, from := range c.EnvFrom {
		var source keySource
		if ref := from.SecretRef; ref != nil {
			source = keySource{readSecret, ref.Name, ref.Optional}
		} else {
			source = keySource{readConfigMap, from.ConfigMapRef.Name, from.ConfigMapRef.Optional}
		}
		data, err := source.keys(ctx, cluster.client, pod)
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
		value, ok, err := valueFrom(ctx, cluster.client, pod, e.ValueFrom, address)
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
func valueFrom(
	ctx context.Context, client kubernetes.Interface, pod *corev1.Pod, from *corev1.EnvVarSource, address string,
) (value string, ok bool, err error) {
	switch {
	case from.FieldRef != nil:
		value, err = fieldValue(pod, from.FieldRef.FieldPath, address)
		return value, true, err
	case from.SecretKeyRef != nil:
		ref := from.SecretKeyRef
		return keySource{readSecret, ref.Name, ref.Optional}.key(ctx, client, pod, ref.Key)
	case from.ConfigMapKeyRef != nil:
		ref := from.ConfigMapKeyRef
		return keySource{readConfigMap, ref.Name, ref.Optional}.key(ctx, client, pod, ref.Key)
	}
	return noResourceValue, true, nil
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
	case "metadata.labels":
		return fieldLines(pod.Labels), nil
	case "metadata.annotations":
		return fieldLines(pod.Annotations), nil
	case "spec.nodeName":
		return pod.Spec.NodeName, nil
	case "spec.serviceAccountName":
		return pod.Spec.ServiceAccountName, nil
	case "status.hostIP", "status.hostIPs", "status.podIP", "status.podIPs":
		return address, nil
	}
	return "", fmt.Errorf("unsupported field path %q", path)
}

// fieldLines is a map as the downward API writes it, a key a line.
func fieldLines(m map[string]string) string {
	var b strings.Builder
	for _, key := range slices.Sorted(maps.Keys(m)) {
		fmt.Fprintf(&b, "%s=%q\n", key, m[key])
	}
	return b.String()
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
			value, ok := env[s[i+2:i+2+end]]
			if !ok {
				value = s[i : i+3+end]
			}
			b.WriteString(value)
			i += 2 + end
		default:
			b.WriteByte('$')
		}
	}
	return b.String()
}
