package workflow

import (
	"context"
	"errors"
	"fmt"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"

	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/objects"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"
)

const maxNodeAdmissionRequestBytes = 16 * 1024

func (g *Service) admissionService() stationidentity.AdmissionService {
	return stationidentity.AdmissionService{Client: g.stationClient, Bootstrap: g.stationBootstrap}
}

func (g *Service) admissions(namespace string) dynamic.ResourceInterface {
	return g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace(namespace)
}

func (g *Service) machines() dynamic.ResourceInterface {
	return g.stationClient.Resource(stationidentity.MachineGVR).Namespace(identity.StationNamespace)
}

func toUnstructured(obj any) (*unstructured.Unstructured, error) {
	raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	if err != nil {
		return nil, err
	}
	return &unstructured.Unstructured{Object: raw}, nil
}

func (g *Service) siteNetworks() dynamic.ResourceInterface {
	return g.stationClient.Resource(stationidentity.SiteNetworkGVR).Namespace(identity.StationNamespace)
}

var errNoSiteNetwork = errors.New("there is no SiteNetwork (station-system/default): a new site is declared in it")

// siteNetwork reads the one SiteNetwork, in which a new site and its hubs are declared.
func (g *Service) siteNetwork(ctx context.Context) (*stationv1alpha1.SiteNetwork, error) {
	network, err := objects.Get[stationv1alpha1.SiteNetwork](ctx, g.siteNetworks(), "default")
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
		ctx context.Context, network *stationv1alpha1.SiteNetwork, options metav1.UpdateOptions,
	) (*stationv1alpha1.SiteNetwork, error) {
		object, err := toUnstructured(network)
		if err != nil {
			return nil, err
		}
		written, err := g.siteNetworks().Update(ctx, object, options)
		if err != nil {
			return nil, err
		}
		generation = written.GetGeneration()
		return network, nil
	}
	err := changeObject(ctx, "default", read, write, change)
	return generation, err
}

func (g *Service) networkEnrollment(ctx context.Context, namespace, name string) (*stationv1alpha1.NetworkEnrollment, error) {
	enrollments := g.stationClient.Resource(stationidentity.NetworkEnrollmentGVR).Namespace(namespace)
	enrollment, err := objects.Get[stationv1alpha1.NetworkEnrollment](ctx, enrollments, name)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &enrollment, nil
}

// admissionAddresses are the tunnel addresses the node admissions hold (pinned, or allocated by station-controller):
// a machine that joined by a code has its address there, not in the SiteNetwork.
func (g *Service) admissionAddresses(ctx context.Context) ([]string, error) {
	admissions, err := objects.List[stationv1alpha1.NodeAdmission](ctx, g.admissions(""), metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list node admissions: %w", err)
	}
	var out []string
	for _, admission := range admissions {
		for _, address := range []string{admission.Spec.Address, admission.Status.Address, admission.Status.JoinAddress} {
			if address != "" {
				out = append(out, address)
			}
		}
	}
	return out, nil
}

// deleteAsRead deletes the object only if it is still the one read: of that UID, and unchanged.
func deleteAsRead(object metav1.Object) metav1.DeleteOptions {
	uid, version := object.GetUID(), object.GetResourceVersion()
	return metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &version}}
}
