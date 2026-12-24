package release

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"

	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/declared"
)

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

// definitionChanges are the definitions a plane (the management plane, or
// the member cluster where) does not hold as the tree states them: absent,
// or a field of what the tree says differs.
func definitionChanges(ctx context.Context, plane dynamic.Interface, definitions []*unstructured.Unstructured, where, commit string) ([]Change, error) {
	var out []Change
	for _, definition := range definitions {
		what := strings.TrimSpace(where + " " + declared.Name(definition))
		current, err := declared.Client(plane, definition).Get(ctx, definition.GetName(), metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			out = append(out, Change{Stage: "crds-rbac", What: what, From: "", To: "as in " + short(commit)})
			continue
		case err != nil:
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		differs := declared.Lacks(current, definition)
		// A role's rules grant more for a field they no longer state (resourceNames), and a binding's subjects are
		// all it binds: there what only the plane has is a difference too.
		for _, field := range []string{"rules", "subjects"} {
			if definition.Object[field] != nil && len(differs) == 0 {
				differs = declared.Differences(map[string]any{field: current.Object[field]}, map[string]any{field: definition.Object[field]}, true)
			}
		}
		if len(differs) > 0 {
			var at []string
			for _, difference := range differs[:min(3, len(differs))] {
				at = append(at, fmt.Sprintf("%s: %s, %s stated", difference.Path, short(difference.From), short(difference.To)))
			}
			out = append(out, Change{Stage: "crds-rbac", What: what, From: "differs at " + strings.Join(at, "; "), To: "as in " + short(commit)})
		}
	}
	return out, nil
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
	if err := declared.Apply(ctx, r.Site.Management, r.Tree.Definitions, "", nil); err != nil {
		return err
	}
	for _, cluster := range slices.Sorted(maps.Keys(r.Site.MemberDefinitions)) {
		if err := declared.Apply(ctx, r.Site.MemberDefinitions[cluster], r.Tree.MemberDefinitions, cluster, r.memberLease(cluster)); err != nil {
			return err
		}
	}
	return nil
}
