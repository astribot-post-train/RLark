package containernode

import (
	"context"
	"fmt"
	"maps"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/utils/ptr"
)

// keySource is a Secret or a ConfigMap that a pod's environment or volumes take keys of.
type keySource struct {
	read     func(ctx context.Context, client kubernetes.Interface, namespace, name string) (map[string][]byte, error)
	name     string
	optional *bool
}

// keys reads the source in the pod's namespace; a missing optional one has none.
func (s keySource) keys(ctx context.Context, client kubernetes.Interface, pod *corev1.Pod) (map[string][]byte, error) {
	data, err := s.read(ctx, client, pod.Namespace, s.name)
	if apierrors.IsNotFound(err) && ptr.Deref(s.optional, false) {
		return nil, nil
	}
	return data, err
}

// key reads one key; ok is false when it or the source is optional and absent.
func (s keySource) key(ctx context.Context, client kubernetes.Interface, pod *corev1.Pod, key string) (value string, ok bool, err error) {
	data, err := s.keys(ctx, client, pod)
	if err != nil {
		return "", false, err
	}
	found, ok := data[key]
	if !ok && !ptr.Deref(s.optional, false) {
		return "", false, fmt.Errorf("key %q not found in %s", key, s.name)
	}
	return string(found), ok, nil
}

func readSecret(ctx context.Context, client kubernetes.Interface, namespace, name string) (map[string][]byte, error) {
	secret, err := client.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	return secret.Data, nil
}

func readConfigMap(ctx context.Context, client kubernetes.Interface, namespace, name string) (map[string][]byte, error) {
	configMap, err := client.CoreV1().ConfigMaps(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	data := map[string][]byte{}
	for key, value := range configMap.Data {
		data[key] = []byte(value)
	}
	maps.Copy(data, configMap.BinaryData)
	return data, nil
}
