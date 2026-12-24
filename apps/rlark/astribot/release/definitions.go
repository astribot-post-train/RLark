package release

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/yaml"

	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
)

// definitionKinds is where each kind of definition is written.
var definitionKinds = map[string]struct {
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

// ParseDefinitions reads the objects of a file of definitions (YAML documents), each of a kind the release writes.
func ParseDefinitions(name string, data []byte) ([]*unstructured.Unstructured, error) {
	definitions, err := parseObjects(name, data)
	if err != nil {
		return nil, err
	}
	for _, definition := range definitions {
		if _, known := definitionKinds[definition.GetKind()]; !known {
			return nil, fmt.Errorf("%s: a %s is not a definition the release writes", name, definition.GetKind())
		}
	}
	return definitions, nil
}

// parseObjects reads the objects of a file of YAML documents; an empty document is none.
func parseObjects(name string, data []byte) ([]*unstructured.Unstructured, error) {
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

// identityDefinitions are what each of RLark's own clients of the management plane may do there, as this release's
// rlarkadm states it (identity.RLark): the ClusterRole of its rules and its binding. The release writes them with the
// CRDs, so a component that comes with new permissions has them before it starts. The ServiceAccount and its token
// are rlarkadm identity's, which a release does not touch; Station's are in its management RBAC.
func identityDefinitions() []*unstructured.Unstructured {
	var out []*unstructured.Unstructured
	add := func(object runtime.Object) {
		data, _ := runtime.DefaultUnstructuredConverter.ToUnstructured(object)
		out = append(out, &unstructured.Unstructured{Object: data})
	}
	for _, c := range identity.RLark() {
		role := c.ClusterRole
		if c.Rules != nil {
			role = c.Name
			add(&rbacv1.ClusterRole{
				TypeMeta:   metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "ClusterRole"},
				ObjectMeta: metav1.ObjectMeta{Name: role}, Rules: c.Rules,
			})
		}
		add(&rbacv1.ClusterRoleBinding{
			TypeMeta:   metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "ClusterRoleBinding"},
			ObjectMeta: metav1.ObjectMeta{Name: c.Name},
			RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: role},
			Subjects:   []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: c.ServiceAccount, Namespace: c.Namespace}},
		})
	}
	return out
}

func definitionClient(management dynamic.Interface, definition *unstructured.Unstructured) dynamic.ResourceInterface {
	kind := definitionKinds[definition.GetKind()]
	if kind.namespaced {
		return management.Resource(kind.resource).Namespace(definition.GetNamespace())
	}
	return management.Resource(kind.resource)
}

func definitionName(definition *unstructured.Unstructured) string {
	return strings.Trim(definition.GetKind()+" "+definition.GetNamespace()+"/"+definition.GetName(), "/")
}

// definitionChanges are the definitions a plane (the management plane, or
// the member cluster where) does not hold as the tree states them: absent,
// or a field of what the tree says differs.
func definitionChanges(ctx context.Context, plane dynamic.Interface, definitions []*unstructured.Unstructured, where, commit string) ([]Change, error) {
	var out []Change
	for _, definition := range definitions {
		what := strings.TrimSpace(where + " " + definitionName(definition))
		current, err := definitionClient(plane, definition).Get(ctx, definition.GetName(), metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			out = append(out, Change{Stage: "crds-rbac", What: what, From: "", To: "as in " + short(commit)})
			continue
		case err != nil:
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		has, want := jsonValue(current.Object).(map[string]any), jsonValue(stated(definition)).(map[string]any)
		differs := differences(has, want, false)
		// A role's rules grant more for a field they no longer state (resourceNames), and a binding's subjects are
		// all it binds: there what only the plane has is a difference too.
		for _, field := range []string{"rules", "subjects"} {
			if want[field] != nil && len(differs) == 0 {
				differ(field, has[field], want[field], true, &differs)
			}
		}
		if len(differs) > 0 {
			var at []string
			for _, differs := range differs[:min(3, len(differs))] {
				at = append(at, fmt.Sprintf("%s: %s, %s stated", differs.path, short(differs.from), short(differs.to)))
			}
			out = append(out, Change{Stage: "crds-rbac", What: what, From: "differs at " + strings.Join(at, "; "), To: "as in " + short(commit)})
		}
	}
	return out, nil
}

// stated is what a definition states beyond its metadata and status.
func stated(definition *unstructured.Unstructured) map[string]any {
	want := maps.Clone(definition.Object)
	delete(want, "metadata")
	delete(want, "status")
	return want
}

// ApplyDefinitions writes each definition as it is stated into a plane (the management plane, or the member cluster
// where); check, where there is one, is to hold before each write.
func ApplyDefinitions(ctx context.Context, plane dynamic.Interface, definitions []*unstructured.Unstructured, where string, check func(context.Context) error) error {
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
		if _, err := definitionClient(plane, definition).Patch(ctx, definition.GetName(), types.ApplyPatchType, data,
			metav1.PatchOptions{FieldManager: "rlark-release", Force: &force}); err != nil {
			return fmt.Errorf("%s: %w", strings.TrimSpace(where+" "+definitionName(definition)), err)
		}
	}
	return nil
}

// treeDefinitionChanges are the tree's definitions the management plane and each member cluster do not hold as stated.
func (r *Run) treeDefinitionChanges(ctx context.Context, _ State) ([]Change, error) {
	if r.Tree == nil {
		return nil, nil
	}
	changes, err := definitionChanges(ctx, r.Site.Management, r.Tree.Definitions, "", r.Tree.Commit)
	if err != nil {
		return nil, err
	}
	for _, cluster := range slices.Sorted(maps.Keys(r.Site.MemberDefinitions)) {
		member, err := definitionChanges(ctx, r.Site.MemberDefinitions[cluster], r.Tree.MemberDefinitions, cluster, r.Tree.Commit)
		if err != nil {
			return nil, err
		}
		changes = append(changes, member...)
	}
	return changes, nil
}

func (r *Run) applyTreeDefinitions(ctx context.Context, _ State) error {
	if err := ApplyDefinitions(ctx, r.Site.Management, r.Tree.Definitions, "", nil); err != nil {
		return err
	}
	for _, cluster := range slices.Sorted(maps.Keys(r.Site.MemberDefinitions)) {
		if err := ApplyDefinitions(ctx, r.Site.MemberDefinitions[cluster], r.Tree.MemberDefinitions, cluster, r.memberLease(cluster)); err != nil {
			return err
		}
	}
	return nil
}
