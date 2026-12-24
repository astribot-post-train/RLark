package rlarkctl

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	station "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/spf13/cobra"
)

// handoverPoll is how often a handover or power change is checked; one robot takes a few seconds.
const handoverPoll = 500 * time.Millisecond

// handover is a change of robots' holder: what the command is called and says of it, and its flags.
type handover struct {
	verb, holder       string
	short, consequence string

	namespace       string
	timeout         time.Duration
	noWait, offline bool
}

func (o *options) robotTakeover(list operation) *cobra.Command {
	return o.handoverCommand(list, &handover{
		verb: "takeover", holder: stations.RobotHeldRLark, short: "Take robots over from their vendor's software",
		consequence: "Any open vendor teleoperation session is ended and restarted when the robots are returned, so make sure " +
			"nobody is using them. Motors and driver are left as they are.",
	})
}

func (o *options) robotReturn(list operation) *cobra.Command {
	h := &handover{
		verb: "return", holder: stations.RobotHeldVendor, short: "Return robots to their vendor's software",
		consequence: "RLark stops its node on each robot, and a robot held by a Run is refused. Motors and driver are left " +
			"as they are, and the vendor teleoperation that was open is restarted.",
	}
	cmd := o.handoverCommand(list, h)
	cmd.Flags().BoolVar(&h.offline, "offline", false, "Return robots that do not answer now; the on-robot steps of the return run when each answers again")
	return cmd
}

// handoverCommand asks for the holder of several robots at once and waits until they have changed hands.
func (o *options) handoverCommand(list operation, h *handover) *cobra.Command {
	short := h.short + " and wait until they have changed hands"
	cmd := &cobra.Command{
		Use: h.verb + " <name...>", Short: short, Long: short + ".\n" + h.consequence,
		RunE: o.api(func(cmd *cobra.Command, c *client, args []string) error {
			targets, err := o.agree(cmd, c, list, url.Values{"namespace": {h.namespace}}, args, h.short, "\n"+h.consequence)
			if err != nil {
				return err
			}
			machines := &machineCache{c: c}
			return atOnce(cmd, targets, func(target picked) error { return h.hold(cmd, c, machines, target) })
		}),
	}
	o.selectFlag(cmd)
	namespaceFlag(cmd, &h.namespace)
	cmd.Flags().DurationVar(&h.timeout, "timeout", 30*time.Minute, "How long a robot may take")
	cmd.Flags().BoolVar(&h.noWait, "no-wait", false, "Ask for it only")
	return cmd
}

// hold asks for the robot's holder and waits until its Node and its machine have changed hands.
func (h *handover) hold(cmd *cobra.Command, c *client, machines *machineCache, target picked) error {
	ctx := cmd.Context()
	at, err := c.place(ctx, target.name, cmp.Or(h.namespace, target.namespace), "")
	if err != nil {
		return err
	}
	// A problem of the operation that stopped stays until the station-controller starts the new one.
	before, err := machines.machine(ctx, target.name, at.cluster)
	if err != nil {
		return err
	}
	stopped := ""
	if before.Problem != "" {
		stopped = before.Operation
	}
	body := object{"holder": h.holder}
	if h.offline {
		body["offline"] = true
	}
	address := withQuery(nodes+"/"+url.PathEscape(target.name)+"/robot-holder", url.Values{"namespace": {at.namespace}})
	if _, err := c.call(ctx, http.MethodPut, address, body); err != nil {
		return err
	}
	say(cmd, target.name, "asked for")
	if h.noWait {
		return nil
	}
	return h.await(cmd, c, machines, target.name, at, stopped)
}

// await waits until the machine and the Node have the holder; stopped is an earlier operation, whose problem
// is not of this one.
func (h *handover) await(cmd *cobra.Command, c *client, machines *machineCache, name string, at place, stopped string) error {
	ctx := cmd.Context()
	last := ""
	return pollEvery(ctx, h.timeout, handoverPoll, func() (bool, error) {
		machine, err := machines.machine(ctx, name, at.cluster)
		if err != nil {
			return false, unlessRetryable(err)
		}
		if machine.Phase == string(station.MachineAdmitted) {
			stage, err := handoverStage(machine, stopped)
			if stage != "" && stage != last {
				last = stage
				say(cmd, name, stage)
			}
			return false, err
		}
		node, err := c.node(ctx, name, at.namespace)
		if err != nil {
			return false, unlessRetryable(err)
		}
		if node.Labels[stations.RobotHolderLabel] != h.holder || machine.Holder != h.holder {
			return false, nil
		}
		say(cmd, name, "held by "+h.holder)
		return true, nil
	})
}

// handoverStage is the last stage the machine's handover completed, or the problem that stopped it; "" while the machine
// still shows the earlier operation.
func handoverStage(machine stations.Machine, earlier string) (string, error) {
	switch {
	case earlier != "" && machine.Operation == earlier:
		return "", nil
	case machine.Problem != "":
		return "", fmt.Errorf("stopped: %s %s (the same command tries again)", machine.Problem, machine.Message)
	case machine.Join == nil || machine.Join.Stage == "":
		return "started", nil
	}
	return machine.Join.Stage, nil
}

// machineCache shares one read of the machine list between the robots being waited for. A read is reused for half a
// poll, so a wait right after a read does not see a change a whole poll late.
type machineCache struct {
	c        *client
	reading  sync.Mutex
	machines []stations.Machine
	readAt   time.Time
}

// machine returns the site's machine record for a node in a cluster.
func (m *machineCache) machine(ctx context.Context, node, cluster string) (stations.Machine, error) {
	m.reading.Lock()
	defer m.reading.Unlock()
	if time.Since(m.readAt) >= handoverPoll/2 {
		machines, err := readList[stations.Machine](ctx, m.c, "/api/v1/station/machines", nil, items)
		if err != nil {
			return stations.Machine{}, err
		}
		m.machines, m.readAt = machines, time.Now()
	}
	var found []stations.Machine
	for _, machine := range m.machines {
		if machine.NodeName == node && machine.ClusterID == cluster {
			found = append(found, machine)
		}
	}
	if len(found) != 1 {
		return stations.Machine{}, fmt.Errorf("%d machines are this node", len(found))
	}
	return found[0], nil
}
