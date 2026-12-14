package nodeagent

import (
	"context"
	"errors"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

// ErrImageDeclarationChanged is terminal for the current attempt. A concurrent
// operator change must be reviewed before another attempt takes a new snapshot.
var ErrImageDeclarationChanged = errors.New("node Agent image declaration changed")

// ImageChange is the part of a Cluster declaration that a release may change.
// The UID and old image come from its snapshot, not the most recent read.
type ImageChange struct {
	Cluster  string
	UID      types.UID
	From, To string
}

type clusterImages interface {
	Get(context.Context, string, metav1.GetOptions, ...string) (*unstructured.Unstructured, error)
	Update(context.Context, *unstructured.Unstructured, metav1.UpdateOptions, ...string) (*unstructured.Unstructured, error)
}

// ChangeDeclaredImage compares an enabled declaration against the attempt's
// snapshot, then updates only spec.nodeAgents.image. The Kubernetes
// resourceVersion on the object fences changes between the read and write.
func ChangeDeclaredImage(ctx context.Context, clusters clusterImages, change ImageChange, checkLease func(context.Context) error) error {
	cluster, err := clusters.Get(ctx, change.Cluster, metav1.GetOptions{})
	if err != nil {
		return err
	}
	var typed rlarkv1alpha1.Cluster
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(cluster.Object, &typed); err != nil {
		return fmt.Errorf("decode Cluster %s: %w", change.Cluster, err)
	}
	declared := ptr.Deref(typed.Spec.NodeAgents, rlarkv1alpha1.ClusterNodeAgents{})
	image := declared.Image
	if typed.UID != change.UID || typed.DeletionTimestamp != nil || !declared.Enabled || (image != change.From && image != change.To) {
		return fmt.Errorf("cluster %s: %w", change.Cluster, ErrImageDeclarationChanged)
	}
	if err := checkLease(ctx); err != nil {
		return fmt.Errorf("check member lease before changing node Agent image: %w", err)
	}
	if image == change.To {
		return nil
	}
	updated := cluster.DeepCopy()
	if err := unstructured.SetNestedField(updated.Object, change.To, "spec", "nodeAgents", "image"); err != nil {
		return err
	}
	_, err = clusters.Update(ctx, updated, metav1.UpdateOptions{})
	return err
}
