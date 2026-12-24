package workflow

import (
	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
)

const machineNamespace = identity.StationNamespace
const maxNodeAdmissionRequestBytes = 16 * 1024

func (g *Service) admissionService() stationidentity.AdmissionService {
	return stationidentity.AdmissionService{Client: g.stationClient, Bootstrap: g.stationBootstrap}
}
