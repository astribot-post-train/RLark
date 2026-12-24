package controller

import (
	"encoding/json"

	"k8s.io/apimachinery/pkg/types"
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

func (c metadataChange) patch() client.Patch { return client.RawPatch(types.MergePatchType, c.data()) }
