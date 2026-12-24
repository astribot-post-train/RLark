package controller

import (
	"context"
	"encoding/json"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// metadataChange is what a merge patch says of an object's metadata: the keys it names get their value, or go where
// that is nil, and every other one stays. With a UID it lands on that instance or fails.
type metadataChange struct {
	UID         string         `json:"uid,omitempty"`
	Labels      map[string]any `json:"labels,omitempty"`
	Annotations map[string]any `json:"annotations,omitempty"`
}

func (c metadataChange) data() []byte {
	data, _ := json.Marshal(map[string]any{"metadata": c})
	return data
}

// patch is the change for an object of the management plane.
func (c metadataChange) patch() client.Patch { return client.RawPatch(types.MergePatchType, c.data()) }

// patchMemberNode makes the change on a Node of a member cluster.
func (c metadataChange) patchMemberNode(ctx context.Context, member kubernetes.Interface, name string) error {
	_, err := member.CoreV1().Nodes().Patch(ctx, name, types.MergePatchType, c.data(), metav1.PatchOptions{})
	return err
}
