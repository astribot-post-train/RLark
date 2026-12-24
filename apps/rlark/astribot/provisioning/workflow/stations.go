package workflow

import (
	"context"
	"errors"
	"fmt"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"

	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeadmission"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const maxNodeAdmissionRequestBytes = 16 * 1024

func (g *Service) admissionService() nodeadmission.Service {
	return nodeadmission.Service{Client: g.stationClient, Bootstrap: g.stationBootstrap}
}

func (g *Service) admissions(namespace string) dynamic.ResourceInterface {
	return g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace(namespace)
}

func (g *Service) machines() dynamic.ResourceInterface {
	return g.stationClient.Resource(stationidentity.MachineGVR).Namespace(identity.StationNamespace)
}

func (g *Service) siteNetworks() dynamic.ResourceInterface {
	return g.stationClient.Resource(stationidentity.SiteNetworkGVR).Namespace(identity.StationNamespace)
}

var errNoSiteNetwork = errors.New("there is no SiteNetwork (station-system/default): a new site is declared in it")

// siteNetwork reads the one SiteNetwork, in which a new site and its hubs are declared.
func (g *Service) siteNetwork(ctx context.Context) (*stationv1alpha1.SiteNetwork, error) {
	network, err := typedobject.Get[stationv1alpha1.SiteNetwork](ctx, g.siteNetworks(), "default")
	if apierrors.IsNotFound(err) {
		return nil, errNoSiteNetwork
	}
	if err != nil {
		return nil, fmt.Errorf("read the SiteNetwork: %w", err)
	}
	return &network, nil
}

// editSiteNetwork changes the SiteNetwork as it is now, again when another write came between, and answers the
// generation that holds the change.
func (g *Service) editSiteNetwork(ctx context.Context, change func(*stationv1alpha1.SiteNetwork) error) (int64, error) {
	generation := int64(0)
	read := func(ctx context.Context, _ string, _ metav1.GetOptions) (*stationv1alpha1.SiteNetwork, error) {
		return g.siteNetwork(ctx)
	}
	write := func(
		ctx context.Context, network *stationv1alpha1.SiteNetwork, _ metav1.UpdateOptions,
	) (*stationv1alpha1.SiteNetwork, error) {
		written, err := typedobject.Update(ctx, g.siteNetworks(), network)
		generation = written.Generation
		return &written, err
	}
	err := changeObject(ctx, "default", read, write, change)
	return generation, err
}

// declaredDocument waits for the first tunnel document station-controller publishes for a node declared by its key, from
// a SiteNetwork of generation or later; late says that it did not in 2 min.
func (g *Service) declaredDocument(ctx context.Context, cluster, node string, generation int64, late string) (string, error) {
	document := ""
	err := g.await(2*time.Minute, func() string { return late }, func() (bool, error) {
		network, err := g.siteNetwork(ctx)
		if err != nil {
			return false, err
		}
		document = provisioning.Declared(network, cluster, node)
		return document != "" && network.Status.ObservedGeneration >= generation, nil
	})
	return document, err
}

// takenDeclaration is the first tunnel document of a node declared by its key, which station-controller published when
// it took the declaration.
func (g *Service) takenDeclaration(ctx context.Context, cluster, node string) (string, error) {
	network, err := g.siteNetwork(ctx)
	if err != nil {
		return "", err
	}
	document := provisioning.Declared(network, cluster, node)
	if document == "" {
		return "", fmt.Errorf("SiteNetwork status.declared has no tunnel document for %s: "+
			"station-controller has not taken the declaration", node)
	}
	return document, nil
}

// networkEnrollment is the network enrollment of a node, nil when it has none.
func (g *Service) networkEnrollment(ctx context.Context, namespace, name string) (*stationv1alpha1.NetworkEnrollment, error) {
	enrollments := g.stationClient.Resource(stationidentity.NetworkEnrollmentGVR).Namespace(namespace)
	enrollment, err := typedobject.Get[stationv1alpha1.NetworkEnrollment](ctx, enrollments, name)
	if err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	return &enrollment, nil
}

// admissionAddresses are the tunnel addresses the node admissions hold (pinned, or allocated by station-controller):
// a machine that joined by a code has its address there, not in the SiteNetwork. One not given yet is empty.
func (g *Service) admissionAddresses(ctx context.Context) ([]string, error) {
	admissions, err := typedobject.ListAll[stationv1alpha1.NodeAdmission](ctx, g.admissions(""), "node admissions")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, admission := range admissions {
		out = append(out, admission.Spec.Address, admission.Status.Address, admission.Status.JoinAddress)
	}
	return out, nil
}

// deleteAsRead deletes the object only if it is still the one read: of that UID, and unchanged.
func deleteAsRead(object metav1.Object) metav1.DeleteOptions {
	uid, version := object.GetUID(), object.GetResourceVersion()
	return metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &version}}
}
