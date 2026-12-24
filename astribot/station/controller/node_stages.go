package controller

import stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"

// The stages of the operations, as a NodeOperation's status names them.
const (
	stagePreflight          = "Preflight"
	stageUplink             = "Uplink"
	stagePush               = "Push"
	stageInstall            = "Install"
	stageVerifyNode         = "VerifyNode"
	stageVerifyRLark        = "VerifyRLark"
	stageVerifyAddons       = "VerifyAddons"
	stageRotateEntryHostKey = "RotateEntryHostKey"

	stagePowerOff      = "PowerOff"
	stageDrain         = "Drain"
	stageRemovePeer    = "RemovePeer"
	stageReset         = "Reset"
	stageDeleteNode    = "DeleteNode"
	stageVerifyRemoval = "VerifyRemoval"

	// The change of a robot's hands (handover.go).
	stageIdle        = "Idle"
	stageResume      = "Resume"
	stageDeclare     = "Declare"
	stageSettle      = "Settle"
	stageSchedulable = "Schedulable"
	stagePark        = "Park"
	stageHold        = "Hold"
)

// verifyStages only read the member API and what RLark has of the node.
var verifyStages = []string{stageVerifyNode, stageVerifyRLark}

// operationKind is what an operation does, which its action alone does not say: each kind has stages of its own.
type operationKind string

const (
	// kindJoin installs a machine by the installer an operator's typed command runs.
	kindJoin operationKind = "Join"
	// kindRejoin brings a joined robot back as the node it is; its Preflight is the whole of it (node_rejoin.go).
	kindRejoin operationKind = "Rejoin"
	// kindVendorJoin installs a robot that stays its vendor's, and becomes no node.
	kindVendorJoin operationKind = "VendorJoin"
	// kindTakeover installs a robot its vendor had, kindResume starts the components one kept.
	kindTakeover operationKind = "Takeover"
	kindResume   operationKind = "Resume"
	// kindReturn gives a robot back: the node leaves its cluster and keeps its peer and its components.
	kindReturn operationKind = "Return"
	// kindOfflineReturn is a return without the robot: what is done on it (Park) is owed (HandoverOwedAnnotation).
	kindOfflineReturn operationKind = "OfflineReturn"
	kindRemove        operationKind = "Remove"
)

var installerStages = []string{
	stagePreflight, stageUplink, stagePush, stageInstall, stageVerifyNode, stageVerifyRLark, stageVerifyAddons, stageRotateEntryHostKey,
}

var stagesOfKind = map[operationKind][]string{
	kindJoin:       installerStages,
	kindRejoin:     {stagePreflight, stageVerifyNode, stageVerifyRLark},
	kindVendorJoin: {stagePreflight, stageUplink, stagePush, stageInstall},
	// The entry device keeps its keys in both: what the vendor's software trusts of it stays.
	kindTakeover: {
		stageIdle, stagePreflight, stageUplink, stagePush, stageInstall,
		stageVerifyNode, stageVerifyRLark, stageSettle, stageVerifyAddons, stageSchedulable,
	},
	kindResume:        {stageResume, stageVerifyNode, stageDeclare, stageVerifyRLark, stageSchedulable},
	kindReturn:        {stagePreflight, stagePark, stageDrain, stageDeleteNode, stageHold},
	kindOfflineReturn: {stagePreflight, stageDrain, stageDeleteNode, stageHold},
	kindRemove:        {stagePreflight, stagePowerOff, stageDrain, stageRemovePeer, stageReset, stageDeleteNode, stageVerifyRemoval},
}

// kindOf is empty for an action this program does not know.
func kindOf(op *stationv1alpha1.NodeOperation) operationKind {
	switch op.Spec.Action {
	case stationv1alpha1.NodeOperationJoin:
		return kindOfJoin(op)
	case stationv1alpha1.NodeOperationReturn:
		if op.Annotations[robotOfflineOperation] != "" {
			return kindOfflineReturn
		}
		return kindReturn
	case stationv1alpha1.NodeOperationRemove:
		return kindRemove
	}
	return ""
}

func kindOfJoin(op *stationv1alpha1.NodeOperation) operationKind {
	switch {
	case isRejoin(op):
		return kindRejoin
	case op.Spec.Holder == stationv1alpha1.RobotHeldVendor:
		return kindVendorJoin
	case op.Spec.Holder == stationv1alpha1.RobotHeldRLark && op.Annotations[robotKeptOperation] != "":
		return kindResume
	case op.Spec.Holder == stationv1alpha1.RobotHeldRLark:
		return kindTakeover
	}
	return kindJoin
}

func operationStages(op *stationv1alpha1.NodeOperation) ([]string, bool) {
	stages, ok := stagesOfKind[kindOf(op)]
	return stages, ok
}
