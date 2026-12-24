package workflow

import (
	"context"
	"errors"
	"fmt"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/util/retry"
)

const machineNamespace = "station-system"
const maxNodeAdmissionRequestBytes = 16 * 1024

func (g *Service) admissionService() stationidentity.AdmissionService {
	return stationidentity.AdmissionService{Client: g.stationClient, Bootstrap: g.stationBootstrap}
}

func (g *Service) admissions(namespace string) dynamic.ResourceInterface {
	return g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace(namespace)
}

func (g *Service) machines() dynamic.ResourceInterface {
	return g.stationClient.Resource(stationidentity.MachineGVR).Namespace(machineNamespace)
}

func fromUnstructured[T any](u *unstructured.Unstructured) (*T, error) {
	var out T
	return &out, runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &out)
}

func toUnstructured(obj any) (*unstructured.Unstructured, error) {
	raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	if err != nil {
		return nil, err
	}
	return &unstructured.Unstructured{Object: raw}, nil
}

func (g *Service) siteNetworks() dynamic.ResourceInterface {
	return g.stationClient.Resource(stationidentity.SiteNetworkGVR).Namespace(machineNamespace)
}

var errNoSiteNetwork = errors.New("there is no SiteNetwork (station-system/default): a new site is declared in it")

// siteNetwork reads the one SiteNetwork, in which a new site and its hubs are declared.
func (g *Service) siteNetwork(ctx context.Context) (*stationv1alpha1.SiteNetwork, error) {
	object, err := g.siteNetworks().Get(ctx, "default", metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, errNoSiteNetwork
	}
	if err != nil {
		return nil, fmt.Errorf("read the SiteNetwork: %w", err)
	}
	return fromUnstructured[stationv1alpha1.SiteNetwork](object)
}

// editSiteNetwork changes the SiteNetwork as it is now, again when another write came between, and answers the
// generation that holds the change.
func (g *Service) editSiteNetwork(ctx context.Context, change func(*stationv1alpha1.SiteNetwork) error) (int64, error) {
	generation := int64(0)
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		network, err := g.siteNetwork(ctx)
		if err != nil {
			return err
		}
		if err := change(network); err != nil {
			return err
		}
		object, err := toUnstructured(network)
		if err != nil {
			return err
		}
		written, err := g.siteNetworks().Update(ctx, object, metav1.UpdateOptions{})
		if err != nil {
			return err
		}
		generation = written.GetGeneration()
		return nil
	})
	return generation, err
}

func (g *Service) networkEnrollment(ctx context.Context, namespace, name string) (*stationv1alpha1.NetworkEnrollment, error) {
	enrollments := g.stationClient.Resource(stationidentity.NetworkEnrollmentGVR).Namespace(namespace)
	object, err := enrollments.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return fromUnstructured[stationv1alpha1.NetworkEnrollment](object)
}

// admissionAddresses are the tunnel addresses the node admissions hold (pinned, or allocated by station-controller):
// a machine that joined by a code has its address there, not in the SiteNetwork.
func (g *Service) admissionAddresses(ctx context.Context) ([]string, error) {
	admissions, err := g.admissions("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list node admissions: %w", err)
	}
	var out []string
	for i := range admissions.Items {
		admission, err := fromUnstructured[stationv1alpha1.NodeAdmission](&admissions.Items[i])
		if err != nil {
			return nil, fmt.Errorf("decode node admission %s: %w", admissions.Items[i].GetName(), err)
		}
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
