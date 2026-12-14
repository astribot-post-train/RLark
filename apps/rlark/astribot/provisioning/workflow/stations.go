package workflow

import (
	"context"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
)

const machineNamespace = "station-system"
const maxNodeAdmissionRequestBytes = 16 * 1024

func (g *Service) admissionService() stationidentity.AdmissionService {
	return stationidentity.AdmissionService{
		SiteNetwork: func(ctx context.Context) (*unstructured.Unstructured, error) {
			return stationidentity.ReadSiteNetwork(ctx, g.stationClient)
		},
		Admissions: func(namespace string) dynamic.ResourceInterface {
			return g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace(namespace)
		},
		NodeClasses: g.stationClient.Resource(stationidentity.NodeClassGVR),
		Bootstrap:   g.stationBootstrap,
	}
}
