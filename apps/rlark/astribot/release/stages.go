package release

import (
	"context"
	_ "embed"
	"fmt"
	"slices"

	"github.com/rlinf/rlark/apps/rlark/astribot/release/controlplane"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/observe"
	"sigs.k8s.io/yaml"
)

// StagesYAML is the order of this build's batch. It is in the binary so that
// the checks a stage names are the ones this build has.
//
//go:embed stages.yaml
var StagesYAML []byte

// shippedStages are the stages of StagesYAML. A file that does not load is a broken build.
var shippedStages = func() []Stage {
	stages, err := LoadStages(StagesYAML)
	if err != nil {
		panic(err)
	}
	return stages
}()

// Stage is one step of a batch; stages.yaml describes the fields.
type Stage struct {
	Name  string              `json:"name"`
	Gate  []observe.Condition `json:"gate,omitempty"`
	Check []observe.Condition `json:"check,omitempty"`
	Note  string              `json:"note,omitempty"`
	// Recreates are the owners ("<namespace>/<owner>", path patterns) whose
	// Pods the stage replaces; a Pod of any other owner replaced meanwhile
	// stops the run.
	Recreates []string `json:"recreates,omitempty"`
	// Back: the stage is walked when a run goes back too.
	Back bool `json:"back,omitempty"`
	// TimeoutFactor is how many times the run's timeout the stage may take.
	TimeoutFactor int `json:"timeoutFactor,omitempty"`

	kind stageKind
}

// LoadStages reads a stages file: its stages in the file's order, each with what this build does for its name.
func LoadStages(data []byte) ([]Stage, error) {
	var file struct {
		Stages []Stage `json:"stages"`
	}
	if err := yaml.UnmarshalStrict(data, &file); err != nil {
		return nil, err
	}
	before := map[string]bool{}
	for i := range file.Stages {
		stage := &file.Stages[i]
		if before[stage.Name] {
			return nil, fmt.Errorf("stage name %q is used twice", stage.Name)
		}
		kind, known := stageKinds[stage.Name]
		if !known {
			return nil, fmt.Errorf("stage %q is none this build knows", stage.Name)
		}
		stage.kind = kind
		for _, condition := range slices.Concat(stage.Gate, stage.Check) {
			if !condition.Known() {
				return nil, fmt.Errorf("stage %s names %q, which is neither a check nor a check with its level", stage.Name, condition.Check)
			}
		}
		before[stage.Name] = true
	}
	return file.Stages, nil
}

// stageKind is what a stage of stages.yaml does: what it would change, how it changes it, and what it reads back.
type stageKind struct {
	// services are the control plane's services the stage starts anew, after act, where they are not as stated.
	services []string
	// changes are what act would change; the services' are added to them (Run.changes).
	changes func(r *Run, ctx context.Context, current State) ([]Change, error)
	// prepare is done before act, and before the reading back of a stage that is as stated: it brings what left
	// compares with onto the machine and changes nothing that runs.
	prepare func(r *Run, ctx context.Context, current State) error
	act     func(r *Run, ctx context.Context, current State) error
	// left is what keeps what the stage changed from being ready, beside its changes still to make.
	left func(r *Run, ctx context.Context, baseline observe.Snapshot) ([]string, error)
	// recreates are owners whose Pods the stage replaces beside its Recreates, which are named as each cluster has them.
	recreates func(current State) []string
	// always: the stage has no changes of its own, it acts on every run.
	always bool
}

// stageKinds is every stage of stages.yaml by its name.
var stageKinds = map[string]stageKind{
	"images":          {changes: (*Run).imageChanges, act: (*Run).copyImages},
	"prewarm":         {act: (*Run).prewarm, always: true},
	"crds-rbac":       {changes: (*Run).treeDefinitionChanges, act: (*Run).applyTreeDefinitions},
	"gateway":         {services: []string{"rlark-gateway"}, changes: (*Run).composeChanges},
	"station-api":     {services: []string{controlplane.StationAPI}, prepare: (*Run).layInstaller, left: (*Run).stationAPIReady},
	"controller":      {services: []string{controlplane.StationController}, left: (*Run).controllerReady},
	"cluster-agents":  {changes: (*Run).agentChanges, act: (*Run).setAgents, recreates: clusterAgentOwners},
	"node-agents":     {changes: (*Run).nodeAgentChanges, act: (*Run).setNodeAgents, left: (*Run).nodeAgentsLeft},
	"station-agents":  {changes: (*Run).stationAgentChanges, act: (*Run).setStationAgents, left: (*Run).stationAgentsLeft},
	"server":          {services: []string{"rlark-server", "rlark-controller-manager"}},
	"console":         {services: []string{"astribot-iam", "rlark-ui"}, act: (*Run).operatorPreflight},
	"addons":          {changes: (*Run).addonChanges, act: (*Run).putAddons, left: (*Run).addonsLeft},
	stockUpgradeStage: {changes: (*Run).stockUpgradeChanges, act: (*Run).initializeStockMembers},
}
