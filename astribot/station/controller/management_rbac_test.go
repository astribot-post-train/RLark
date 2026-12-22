package controller

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	rbacv1 "k8s.io/api/rbac/v1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/yaml"
)

// managementRules are the rules of the roles bound to station-controller in the management plane.
func managementRules(t *testing.T) []rbacv1.PolicyRule {
	t.Helper()
	data, err := os.ReadFile("../deploy/management-rbac.yaml")
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string][]rbacv1.PolicyRule{}
	var bound []string
	for _, document := range bytes.Split(data, []byte("\n---\n")) {
		// A document is one of either: a role has the rules, its binding the other two.
		var object struct {
			Metadata struct{ Name string }
			Rules    []rbacv1.PolicyRule
			RoleRef  rbacv1.RoleRef
			Subjects []rbacv1.Subject
		}
		if err := yaml.Unmarshal(document, &object); err != nil {
			t.Fatal(err)
		}
		if object.Rules != nil {
			roles[object.Metadata.Name] = object.Rules
		}
		if slices.ContainsFunc(object.Subjects, func(subject rbacv1.Subject) bool { return subject.Name == "station-controller" }) {
			bound = append(bound, object.RoleRef.Name)
		}
	}
	var rules []rbacv1.PolicyRule
	for _, name := range bound {
		rules = append(rules, roles[name]...)
	}
	return rules
}

// asStationController is c with station-controller's rights to write in the management plane, which a fake client does
// not know: a write no role of its grants fails the test.
func asStationController(t *testing.T, c client.WithWatch) client.WithWatch {
	t.Helper()
	rules := managementRules(t)
	allowed := func(verb string, object client.Object, subresource string) error {
		kind, err := c.GroupVersionKindFor(object)
		if err != nil {
			return err
		}
		plural, _ := apimeta.UnsafeGuessKindToResource(kind)
		resource := strings.TrimSuffix(plural.Resource+"/"+subresource, "/")
		for _, rule := range rules {
			if slices.Contains(rule.APIGroups, kind.Group) && slices.Contains(rule.Resources, resource) && slices.Contains(rule.Verbs, verb) {
				return nil
			}
		}
		t.Errorf("management-rbac.yaml does not let station-controller %s %s.%s", verb, resource, kind.Group)
		return fmt.Errorf("%s %s is forbidden", verb, resource)
	}
	return interceptor.NewClient(c, interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, object client.Object, options ...client.CreateOption) error {
			if err := allowed("create", object, ""); err != nil {
				return err
			}
			return c.Create(ctx, object, options...)
		},
		Update: func(ctx context.Context, c client.WithWatch, object client.Object, options ...client.UpdateOption) error {
			if err := allowed("update", object, ""); err != nil {
				return err
			}
			return c.Update(ctx, object, options...)
		},
		Patch: func(ctx context.Context, c client.WithWatch, object client.Object, patch client.Patch, options ...client.PatchOption) error {
			if err := allowed("patch", object, ""); err != nil {
				return err
			}
			return c.Patch(ctx, object, patch, options...)
		},
		Delete: func(ctx context.Context, c client.WithWatch, object client.Object, options ...client.DeleteOption) error {
			if err := allowed("delete", object, ""); err != nil {
				return err
			}
			return c.Delete(ctx, object, options...)
		},
		SubResourceUpdate: func(ctx context.Context, c client.Client, subresource string, object client.Object, options ...client.SubResourceUpdateOption) error {
			if err := allowed("update", object, subresource); err != nil {
				return err
			}
			return c.SubResource(subresource).Update(ctx, object, options...)
		},
		SubResourcePatch: func(ctx context.Context, c client.Client, subresource string, object client.Object, patch client.Patch, options ...client.SubResourcePatchOption) error {
			if err := allowed("patch", object, subresource); err != nil {
				return err
			}
			return c.SubResource(subresource).Patch(ctx, object, patch, options...)
		},
	})
}
