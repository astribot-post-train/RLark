package addon

import (
	"context"
	"fmt"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/rlinf/rlark/apps/rlark/astribot/storageref"
)

// resolveStorage rewrites the volumes of a rendered workload that name an RLark storage. views is loaded on
// first use and reused for the Addon's other objects.
func (r *pullReconciler) resolveStorage(ctx context.Context, object *unstructured.Unstructured, cluster string, views *[]storageref.View) error {
	spec, path, err := storageref.PodSpecOf(object)
	if err != nil || spec == nil || !storageref.HasReferences(spec) {
		return err
	}
	if *views == nil {
		if *views, err = storageref.LoadViews(ctx, r.c.ManagementClient, cluster); err != nil {
			return err
		}
	}
	if err := storageref.Resolve(spec, *views, cluster); err != nil {
		return fmt.Errorf("%s %s: %w", object.GetKind(), object.GetName(), err)
	}
	return storageref.SetPodSpec(object, path, spec)
}
