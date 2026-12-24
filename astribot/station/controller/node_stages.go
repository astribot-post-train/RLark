package controller

import (
	"context"
	"strings"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// OperationStage is a stage of an operation: its name, as a NodeOperation's status has it, and what does it.
type OperationStage struct {
	Name string
	run  stageRun
}

// stageRun observes the stage's effect before it acts, and is done only once current state shows that effect. It answers
// the UID of the Node the operation is of, empty while there is none.
type stageRun func(*NodeLifecycleExecutor, context.Context, *stationv1alpha1.NodeOperation) (done bool, nodeUID string, err error)

// Those of onMachine, onNode and onRobot run on the operation's machine or need its class; the others act on the
// records of the clusters.
var (
	stageInstallable        = OperationStage{"Preflight", onNode(machineStage.canInstall)}
	stageRejoin             = OperationStage{"Preflight", onMachine(machineStage.rejoin)}
	stageRemovable          = OperationStage{"Preflight", (*NodeLifecycleExecutor).removable}
	stageUplink             = OperationStage{"Uplink", onMachine(machineStage.uplink)}
	stagePush               = OperationStage{"Push", onMachine(machineStage.push)}
	stageInstall            = OperationStage{"Install", onNode(machineStage.install)}
	stageVerifyNode         = OperationStage{"VerifyNode", (*NodeLifecycleExecutor).verifyNode}
	stageVerifyRLark        = OperationStage{"VerifyRLark", ofNode((*NodeLifecycleExecutor).verifyRLark)}
	stageVerifyAddons       = OperationStage{"VerifyAddons", onMachine(machineStage.verifyAddons)}
	stageRotateEntryHostKey = OperationStage{"RotateEntryHostKey", onMachine(machineStage.rotateEntryHostKey)}

	stagePowerOff      = OperationStage{"PowerOff", ofLiveNode((*NodeLifecycleExecutor).powerOff)}
	stageDrain         = OperationStage{"Drain", ofLiveNode((*NodeLifecycleExecutor).drain)}
	stageRemovePeer    = OperationStage{"RemovePeer", ofNode((*NodeLifecycleExecutor).removePeer)}
	stageReset         = OperationStage{"Reset", ofLiveNode((*NodeLifecycleExecutor).reset)}
	stageDeleteNode    = OperationStage{"DeleteNode", ofNode((*NodeLifecycleExecutor).deleteNode)}
	stageVerifyRemoval = OperationStage{"VerifyRemoval", ofNode((*NodeLifecycleExecutor).verifyRemoval)}

	// The change of a robot's hands (handover.go).
	stageIdle        = OperationStage{"Idle", onRobot(machineStage.idle)}
	stageResume      = OperationStage{"Resume", onRobot(machineStage.resume)}
	stageDeclare     = OperationStage{"Declare", onMachine(machineStage.declare)}
	stageSettle      = OperationStage{"Settle", onRobot(machineStage.settle)}
	stageSchedulable = OperationStage{"Schedulable", ofNode((*NodeLifecycleExecutor).schedulable)}
	stagePark        = OperationStage{"Park", onRobot(machineStage.park)}
	stageHold        = OperationStage{"Hold", ofNode((*NodeLifecycleExecutor).hold)}
)

// verifyStages only read the member API and what RLark has of the node.
var verifyStages = []string{stageVerifyNode.Name, stageVerifyRLark.Name}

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

var stagesOfKind = map[operationKind][]OperationStage{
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
		names = append(names, stage.Name)
	}
	return names
}

// kindOf is empty for an action this program does not know.
func kindOf(op *stationv1alpha1.NodeOperation) operationKind {
	switch op.Spec.Action {
	case stationv1alpha1.NodeOperationJoin:
		return kindOfJoin(op)
	case stationv1alpha1.NodeOperationReturn:
		if op.Spec.Offline {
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
	case strings.HasPrefix(op.Spec.RequestID, stationv1alpha1.RejoinRequestPrefix):
		return kindRejoin
	case op.Spec.Holder == stationv1alpha1.RobotHeldVendor:
		return kindVendorJoin
	case op.Spec.Holder == stationv1alpha1.RobotHeldRLark && op.Spec.Kept:
		return kindResume
	case op.Spec.Holder == stationv1alpha1.RobotHeldRLark:
		return kindTakeover
	}
	return kindJoin
}
