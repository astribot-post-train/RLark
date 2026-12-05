package workflow

import (
	"context"
	"testing"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/addons"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// A new cluster's Addons are the newest there are: the catalog's when the release states an older one, the release's
// when the catalog has not got it yet, and an installed one that is newer than both stays.
func TestANewClustersAddonsAreTheNewest(t *testing.T) {
	item, _ := addons.Catalog.Get("nvidia-gpu")
	newest := item.Meta().Version
	for name, c := range map[string]struct{ release, installed, want string }{
		"the catalog is ahead of the release": {release: "v0.0.1", installed: "v0.0.1", want: newest},
		"the release is ahead of the catalog": {release: "v99.0.0", installed: "v0.0.1", want: "v99.0.0"},
		"the installed one is ahead of both":  {release: "v0.0.1", installed: "v99.1.0", want: "v99.1.0"},
	} {
		t.Run(name, func(t *testing.T) {
			g := provisionGateway(t, provisionTestNetwork(), &rlarkv1alpha1.Addon{
				ObjectMeta: metav1.ObjectMeta{Name: "nvidia-gpu", Namespace: "rlark-shenzhen-gpu"},
				Spec:       rlarkv1alpha1.AddonSpec{AddonName: "nvidia-gpu", Version: c.installed},
				Status:     rlarkv1alpha1.AddonStatus{Phase: rlarkv1alpha1.AddonPhaseReady},
			})
			g.hooks.PublishAddonPackage = func(_ context.Context, _, addon, version string) (addons.ItemMeta, int, error) {
				var meta addons.ItemMeta
				meta.Name, meta.Version = addon, version
				return meta, 0, nil
			}
			release := provisionRelease{Name: "r", Addons: map[string]releaseAddon{"nvidia-gpu": {Version: c.release, Values: map[string]string{"toolkitImage": "t"}}}}
			if _, err := g.installProvisionAddon(context.Background(), "rlark-shenzhen-gpu", release, provisionAddon{name: "nvidia-gpu"}); err != nil {
				t.Fatal(err)
			}
			addon, err := g.kubeClient.RlinfV1alpha1().Addons("rlark-shenzhen-gpu").Get(context.Background(), "nvidia-gpu", metav1.GetOptions{})
			if err != nil || addon.Spec.Version != c.want || addon.Spec.Values["toolkitImage"] != "t" {
				t.Fatalf("installed %+v (%v), want %s with the release's values", addon.Spec, err, c.want)
			}
		})
	}
}
