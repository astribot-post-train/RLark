package addons

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"
)

var (
	// ErrNotInCatalog is a version neither the catalog holds nor the cluster was ever given.
	ErrNotInCatalog = errors.New("not in the catalog")
	// ErrPublishedOtherwise is a version the cluster was given with other content than the catalog now holds.
	ErrPublishedOtherwise = errors.New("published with other content")
	// ErrMissingRequired is a set of values that leaves a required parameter empty.
	ErrMissingRequired = errors.New("required parameters are missing")
)

// Publish makes the Package of name at version (the catalog's current one when version is empty) available to the
// cluster whose management namespace packages are in, and returns the item's description, if values
// give what it requires. Whoever writes an Addon publishes it first, since the agent renders only from it. A version the
// catalog no longer holds stays usable where it was published.
func Publish(
	ctx context.Context, packages corev1client.ConfigMapInterface, cluster, name, version string, values map[string]string,
) (ItemMeta, error) {
	item, inCatalog := Catalog.GetVersion(name, version)
	if !inCatalog {
		if version == "" {
			return ItemMeta{}, fmt.Errorf("addon %q: %w", name, ErrNotInCatalog)
		}
		published, err := packages.Get(ctx, PackageName(name, version), metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return ItemMeta{}, fmt.Errorf("version %s of addon %q was never published to cluster %s: %w", version, name, cluster, ErrNotInCatalog)
		}
		if err != nil {
			return ItemMeta{}, err
		}
		if item, err = FromPackage(published.Data); err != nil {
			return ItemMeta{}, fmt.Errorf("package %s of cluster %s: %w", published.Name, cluster, err)
		}
		return item.metaFor(values)
	}
	desired := PackageOf(item).ConfigMap(cluster)
	published, err := packages.Get(ctx, desired.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = packages.Create(ctx, desired, metav1.CreateOptions{})
	} else if err == nil && !reflect.DeepEqual(published.Data, desired.Data) {
		return ItemMeta{}, fmt.Errorf("version %s of addon %q, cluster %s: give the changed item a new version: %w", item.Meta().Version, name, cluster, ErrPublishedOtherwise)
	}
	if err != nil {
		return ItemMeta{}, err
	}
	return item.metaFor(values)
}

// metaFor is the item's description, for an Addon whose values give every required parameter.
func (a *Item) metaFor(values map[string]string) (ItemMeta, error) {
	if missing := MissingRequired(a.meta, values); len(missing) > 0 {
		return ItemMeta{}, fmt.Errorf("%w: %s", ErrMissingRequired, strings.Join(missing, ", "))
	}
	return a.meta, nil
}
