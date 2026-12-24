package controller

import (
	"context"
	"encoding/json"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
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

// patchRecord writes what change makes of a record of the management plane; what says in its error what that was for.
// With client.MergeFromWithOptimisticLock it refuses a record written since it was read.
func patchRecord(
	ctx context.Context, writer client.Writer, what string, record client.Object, change func(), options ...client.MergeFromOption,
) error {
	return patchWith(func(patch client.Patch) error { return writer.Patch(ctx, record, patch) }, what, record, change, options)
}

// patchStatus is patchRecord for the record's status.
func patchStatus(
	ctx context.Context, writer client.StatusClient, what string, record client.Object, change func(), options ...client.MergeFromOption,
) error {
	return patchWith(func(patch client.Patch) error { return writer.Status().Patch(ctx, record, patch) }, what, record, change, options)
}

func patchWith(write func(client.Patch) error, what string, record client.Object, change func(), options []client.MergeFromOption) error {
	before := record.DeepCopyObject().(client.Object)
	change()
	if err := write(client.MergeFromWithOptions(before, options...)); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

func conditionOf(kind string, status metav1.ConditionStatus, reason, message string) metav1.Condition {
	return metav1.Condition{Type: kind, Status: status, Reason: reason, Message: message}
}

// deleteRecord deletes a record of the management plane that may be gone already.
func deleteRecord(ctx context.Context, writer client.Writer, what string, record client.Object, options ...client.DeleteOption) error {
	if err := writer.Delete(ctx, record, options...); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}
