package controller

import (
	"context"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// operationStage is a stage of an operation: its name, as a NodeOperation's status has it, and what does it.
type operationStage struct {
	name string
	run  stageRun
}

type stageRun func(*NodeLifecycleExecutor, context.Context, *stationv1alpha1.NodeOperation) (done bool, nodeUID string, err error)

// Those of onMachine, onNode and onRobot run on the operation's machine or need its class; the others act on the
// records of the clusters.
var (
	stageInstallable        = operationStage{"Preflight", onNode(machineStage.canInstall)}
	stageRejoin             = operationStage{"Preflight", onMachine(machineStage.rejoin)}
	stageRemovable          = operationStage{"Preflight", (*NodeLifecycleExecutor).removable}
	stageUplink             = operationStage{"Uplink", onMachine(machineStage.uplink)}
	stagePush               = operationStage{"Push", onMachine(machineStage.push)}
	stageInstall            = operationStage{"Install", onNode(machineStage.install)}
	stageVerifyNode         = operationStage{"VerifyNode", (*NodeLifecycleExecutor).verifyNode}
	stageVerifyRLark        = operationStage{"VerifyRLark", (*NodeLifecycleExecutor).verifyRLark}
	stageVerifyAddons       = operationStage{"VerifyAddons", onMachine(machineStage.verifyAddons)}
	stageRotateEntryHostKey = operationStage{"RotateEntryHostKey", onMachine(machineStage.rotateEntryHostKey)}

	stagePowerOff      = operationStage{"PowerOff", ofLiveNode((*NodeLifecycleExecutor).powerOff)}
	stageDrain         = operationStage{"Drain", ofLiveNode((*NodeLifecycleExecutor).drain)}
	stageRemovePeer    = operationStage{"RemovePeer", ofNode((*NodeLifecycleExecutor).removePeer)}
	stageReset         = operationStage{"Reset", ofLiveNode((*NodeLifecycleExecutor).reset)}
	stageDeleteNode    = operationStage{"DeleteNode", ofNode((*NodeLifecycleExecutor).deleteNode)}
	stageVerifyRemoval = operationStage{"VerifyRemoval", ofNode((*NodeLifecycleExecutor).verifyRemoval)}

	// The change of a robot's hands (handover.go).
	stageIdle        = operationStage{"Idle", onRobot(machineStage.idle)}
	stageResume      = operationStage{"Resume", onRobot(machineStage.resume)}
	stageDeclare     = operationStage{"Declare", onMachine(machineStage.declare)}
	stageSettle      = operationStage{"Settle", onRobot(machineStage.settle)}
	stageSchedulable = operationStage{"Schedulable", (*NodeLifecycleExecutor).schedulable}
	stagePark        = operationStage{"Park", onRobot(machineStage.park)}
	stageHold        = operationStage{"Hold", ofNode((*NodeLifecycleExecutor).hold)}
)

// verifyStages only read the member API and what RLark has of the node.
var verifyStages = []string{stageVerifyNode.name, stageVerifyRLark.name}

// operationKind is what an operation does, which its action alone does not say: each kind has stages of its own.
type operationKind string

const (
	// kindJoin installs a machine by the installer an operator's typed command runs.
	kindJoin operationKind = "Join"
	// kindRejoin brings a joined robot back as the node it is; all it does on the machine is its Preflight (node_rejoin.go).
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

var stagesOfKind = map[operationKind][]operationStage{
	kindJoin: {
		stageInstallable, stageUplink, stagePush, stageInstall,
		stageVerifyNode, stageVerifyRLark, stageVerifyAddons, stageRotateEntryHostKey,
	},
	kindRejoin:     {stageRejoin, stageVerifyNode, stageVerifyRLark},
	kindVendorJoin: {stageInstallable, stageUplink, stagePush, stageInstall},
	// The entry device keeps its keys in both: what the vendor's software trusts of it stays.
	kindTakeover: {
		stageIdle, stageInstallable, stageUplink, stagePush, stageInstall,
		stageVerifyNode, stageVerifyRLark, stageSettle, stageVerifyAddons, stageSchedulable,
	},
	kindResume:        {stageResume, stageVerifyNode, stageDeclare, stageVerifyRLark, stageSchedulable},
	kindReturn:        {stageRemovable, stagePark, stageDrain, stageDeleteNode, stageHold},
	kindOfflineReturn: {stageRemovable, stageDrain, stageDeleteNode, stageHold},
	kindRemove:        {stageRemovable, stagePowerOff, stageDrain, stageRemovePeer, stageReset, stageDeleteNode, stageVerifyRemoval},
}

func stageNames(kind operationKind) []string {
	var names []string
	for _, stage := range stagesOfKind[kind] {
		names = append(names, stage.name)
	}
	return names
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
