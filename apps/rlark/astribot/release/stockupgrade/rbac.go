package stockupgrade

import (
	"context"
	_ "embed"
	"fmt"

	"github.com/rlinf/rlark/apps/rlark/astribot/release/declared"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
)

const rbacOwner = "rlark.io/stock-rbac-cluster-uid"

//go:embed member_rbac.yaml
var memberRBAC []byte

// memberDefinitions are the upgrade executor's RBAC every stock member holds.
var memberDefinitions = func() []*unstructured.Unstructured {
	definitions, err := declared.Definitions("member_rbac.yaml", memberRBAC)
	if err != nil {
		panic(err)
	}
	return definitions
}()

type rbacChange struct {
	object *unstructured.Unstructured
	create bool
}

func (c rbacChange) write(ctx context.Context, plane dynamic.Interface) error {
	client := declared.Client(plane, c.object)
	var err error
	if c.create {
		_, err = client.Create(ctx, c.object, metav1.CreateOptions{})
	} else {
		_, err = client.Update(ctx, c.object, metav1.UpdateOptions{})
	}
	return err
}

// rbacChanges are the definitions the member's plane does not hold as stated.
func rbacChanges(ctx context.Context, plane dynamic.Interface, clusterUID types.UID) ([]rbacChange, error) {
	var changes []rbacChange
	for _, definition := range memberDefinitions {
		current, err := declared.Client(plane, definition).Get(ctx, definition.GetName(), metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			next := definition.DeepCopy()
			next.SetAnnotations(map[string]string{rbacOwner: string(clusterUID)})
			changes = append(changes, rbacChange{object: next, create: true})
			continue
		}
		if err != nil {
			return nil, err
		}
		next, err := updated(current, definition, clusterUID)
		if err != nil {
			return nil, err
		}
		if next != nil {
			changes = append(changes, rbacChange{object: next})
		}
	}
	return changes, nil
}

// updated is current with the definition's content, nil when it has it. A matching manual definition can satisfy the
// policy, but only release-owned objects are reconciled.
func updated(current, definition *unstructured.Unstructured, clusterUID types.UID) (*unstructured.Unstructured, error) {
	owner := current.GetAnnotations()[rbacOwner]
	if current.GetDeletionTimestamp() != nil || (owner != "" && owner != string(clusterUID)) {
		return nil, fmt.Errorf("stock executor %s has a different owner or is being deleted", declared.Name(definition))
	}
	if len(declared.Lacks(current, definition)) == 0 {
		return nil, nil
	}
	if owner == "" {
		return nil, &Deferred{Reason: fmt.Sprintf("manually managed stock executor %s differs from the release definition", declared.Name(definition))}
	}
	// A binding's roleRef cannot be edited in place. A role migration must
	// specify a new binding name so this action never deletes an old binding.
	if current.GetKind() == "RoleBinding" && len(declared.Differences(current.Object["roleRef"], definition.Object["roleRef"], false)) != 0 {
		return nil, fmt.Errorf("stock executor %s changed its immutable roleRef; use a new binding name", declared.Name(definition))
	}
	next := current.DeepCopy()
	for field, value := range declared.Content(definition) {
		if err := unstructured.SetNestedField(next.Object, value, field); err != nil {
			return nil, err
		}
	}
	return next, nil
}
