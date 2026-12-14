package stationidentity

import stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"

// The station.rlark.io resources, as dynamic clients name them.
var (
	MachineGVR           = stationv1alpha1.GroupVersion.WithResource("machines")
	NetworkEnrollmentGVR = stationv1alpha1.GroupVersion.WithResource("networkenrollments")
	NodeAdmissionGVR     = stationv1alpha1.GroupVersion.WithResource("nodeadmissions")
	NodeClassGVR         = stationv1alpha1.GroupVersion.WithResource("nodeclasses")
	NodeOperationGVR     = stationv1alpha1.GroupVersion.WithResource("nodeoperations")
	SiteNetworkGVR       = stationv1alpha1.GroupVersion.WithResource("sitenetworks")
)
