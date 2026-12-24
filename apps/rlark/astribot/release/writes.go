package release

import (
	"context"
	"errors"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/pkg/addons"
)

// ErrRefused is a write the management plane must not take as it is (a required value missing, a version
// the catalog does not have): asking again does not help.
var ErrRefused = errors.New("refused")

// PutAddon writes an Addon of a cluster at the version and values stated, over the values it has now, as the Gateway
// writes one, as the command's own identity in kcp: its Package published first, its required values there
// (addons.Publish).
func (s *Site) PutAddon(ctx context.Context, cluster, name string, stated AddonState, install bool) error {
	managed, err := readCluster(ctx, s.Management, cluster)
	if err != nil {
		return err
	}
	namespace := managed.Spec.AgentNamespace
	client := s.Management.Resource(stationidentity.RLarkAddonGVR).Namespace(namespace)
	object := rlark.Addon{TypeMeta: metav1.TypeMeta{APIVersion: stationidentity.RLarkAddonGVR.GroupVersion().String(), Kind: "Addon"},
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}, Spec: rlark.AddonSpec{AddonName: name}}
	if !install {
		current, err := client.Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return err
		}
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(current.Object, &object); err != nil {
			return err
		}
	}
	meta, err := addons.Publish(ctx, s.Core.CoreV1().ConfigMaps(namespace), namespace, object.Spec.AddonName, stated.Version)
	if errors.Is(err, addons.ErrNotInCatalog) || errors.Is(err, addons.ErrPublishedOtherwise) {
		return fmt.Errorf("%s/%s: %w: %w", cluster, name, ErrRefused, err)
	}
	if err != nil {
		return err
	}
	values := Merged(AddonState{Values: object.Spec.Values}, stated).Values
	if missing := addons.MissingRequired(meta, values); len(missing) > 0 {
		return fmt.Errorf("%s/%s: %w: required parameters are missing: %v", cluster, name, ErrRefused, missing)
	}
	object.Spec.Version, object.Spec.Values = meta.Version, values
	content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&object)
	if err != nil {
		return err
	}
	if install {
		_, err = client.Create(ctx, &unstructured.Unstructured{Object: content}, metav1.CreateOptions{})
	} else {
		_, err = client.Update(ctx, &unstructured.Unstructured{Object: content}, metav1.UpdateOptions{})
	}
	return err
}
