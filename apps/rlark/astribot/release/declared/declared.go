// Package declared reads the Kubernetes objects the files of a release declare, compares a cluster's with them and
// writes them.
package declared

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/yaml"
)

// kinds is where each kind of definition is written.
var kinds = map[string]struct {
	resource   schema.GroupVersionResource
	namespaced bool
}{
	"CustomResourceDefinition":         {schema.GroupVersionResource{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}, false},
	"ClusterRole":                      {schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterroles"}, false},
	"ClusterRoleBinding":               {schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterrolebindings"}, false},
	"Role":                             {schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "roles"}, true},
	"RoleBinding":                      {schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "rolebindings"}, true},
	"ValidatingAdmissionPolicy":        {schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "validatingadmissionpolicies"}, false},
	"ValidatingAdmissionPolicyBinding": {schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "validatingadmissionpolicybindings"}, false},
	"ServiceAccount":                   {schema.GroupVersionResource{Version: "v1", Resource: "serviceaccounts"}, true},
	"Namespace":                        {schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}, false},
	// A ServiceAccount's token (the release's own in a member cluster).
	"Secret": {schema.GroupVersionResource{Version: "v1", Resource: "secrets"}, true},
}

// Definitions reads the objects of a file of definitions (YAML documents), each of a kind the release writes.
func Definitions(name string, data []byte) ([]*unstructured.Unstructured, error) {
	definitions, err := Objects(name, data)
	if err != nil {
		return nil, err
	}
	for _, definition := range definitions {
		if _, known := kinds[definition.GetKind()]; !known {
			return nil, fmt.Errorf("%s: a %s is not a definition the release writes", name, definition.GetKind())
		}
	}
	return definitions, nil
}

// Objects reads the objects of a file of YAML documents; an empty document is none.
func Objects(name string, data []byte) ([]*unstructured.Unstructured, error) {
	var objects []*unstructured.Unstructured
	for _, document := range bytes.Split(data, []byte("\n---")) {
		var object map[string]any
		if err := yaml.Unmarshal(document, &object); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if object != nil {
			objects = append(objects, &unstructured.Unstructured{Object: object})
		}
	}
	return objects, nil
}

// Client writes objects of the definition's kind, in its namespace where the kind has one, into a plane (the management
// plane or a member cluster).
func Client(plane dynamic.Interface, definition *unstructured.Unstructured) dynamic.ResourceInterface {
	kind := kinds[definition.GetKind()]
	if kind.namespaced {
		return plane.Resource(kind.resource).Namespace(definition.GetNamespace())
	}
	return plane.Resource(kind.resource)
}

// Name is how a definition is named in a line: its kind, namespace and name.
func Name(definition *unstructured.Unstructured) string {
	return strings.Trim(definition.GetKind()+" "+definition.GetNamespace()+"/"+definition.GetName(), "/")
}

// Content is what a definition states beyond its metadata and status.
func Content(definition *unstructured.Unstructured) map[string]any {
	want := maps.Clone(definition.Object)
	delete(want, "metadata")
	delete(want, "status")
	return want
}

// Apply writes each definition as it is stated into a plane (the management plane, or the member cluster
// where); check, where there is one, is to hold before each write.
func Apply(ctx context.Context, plane dynamic.Interface, definitions []*unstructured.Unstructured, where string, check func(context.Context) error) error {
	for _, definition := range definitions {
		data, err := json.Marshal(definition.Object)
		if err != nil {
			return err
		}
		if check != nil {
			if err := check(ctx); err != nil {
				return err
			}
		}
		force := true
		if _, err := Client(plane, definition).Patch(ctx, definition.GetName(), types.ApplyPatchType, data,
			metav1.PatchOptions{FieldManager: "rlark-release", Force: &force}); err != nil {
			return fmt.Errorf("%s: %w", strings.TrimSpace(where+" "+Name(definition)), err)
		}
	}
	return nil
}
