package workflow

import (
	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeadmission"
)

const machineNamespace = identity.StationNamespace
const maxNodeAdmissionRequestBytes = 16 * 1024

func (g *Service) admissionService() nodeadmission.Service {
	return nodeadmission.Service{Client: g.stationClient, Bootstrap: g.stationBootstrap}
}
