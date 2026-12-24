package release

import (
	"context"

	"github.com/rlinf/rlark/apps/rlark/astribot/registry"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/controlplane"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/membercredential"
	"github.com/rlinf/rlark/apps/rlark/pkg/addons"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// Clients are the typed and dynamic clients of a cluster.
func Clients(config *rest.Config) (kubernetes.Interface, dynamic.Interface, error) {
	core, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, nil, err
	}
	dynamicClient, err := dynamic.NewForConfig(config)
	return core, dynamicClient, err
}

// KubeconfigClients are the clients of the cluster a kubeconfig reaches.
func KubeconfigClients(path string) (kubernetes.Interface, dynamic.Interface, error) {
	config, err := clientcmd.BuildConfigFromFlags("", path)
	if err != nil {
		return nil, nil, err
	}
	return Clients(config)
}

// Open reaches the environment as its file says, from the management machine. A run needs VerifyStationOperator too,
// whose package imports this one.
func (e Environment) Open(ctx context.Context) (*Site, error) {
	core, management, err := KubeconfigClients(e.Management.Kubeconfig)
	if err != nil {
		return nil, err
	}
	// The Packages of Addons are published from the catalog the Gateway is given.
	addons.Catalog.SetDirectory(e.AddonCatalog)
	site := &Site{
		Environment: e, Management: management, Core: core,
		Members: map[string]kubernetes.Interface{}, MemberDefinitions: map[string]dynamic.Interface{},
		Plane: controlplane.Compose{Project: e.ControlPlane.Project, File: e.ControlPlane.Compose, Env: e.ControlPlane.Env},
	}
	// The clusters are the management plane's, each by the release's credential for it.
	configs, delisted, err := membercredential.Configs(ctx, management, core)
	if err != nil {
		return nil, err
	}
	site.Delisted = delisted
	for name, config := range configs {
		if site.Members[name], site.MemberDefinitions[name], err = Clients(config); err != nil {
			return nil, err
		}
	}
	// The registry the release is kept in, by the account the management plane holds for it, and the site's own.
	if site.Registry, err = registry.NewClient(ctx, e.Registry.Name, e.Registry.Source, core); err != nil {
		return nil, err
	}
	if site.SiteRegistry, err = registry.NewClient(ctx, e.Registry.Name, e.Registry.Site, core); err != nil {
		return nil, err
	}
	site.Station = &controlplane.StationServices{Dir: e.Station.BootstrapDir, URL: e.Station.BootstrapURL, Registry: site.Registry}
	return site, nil
}
