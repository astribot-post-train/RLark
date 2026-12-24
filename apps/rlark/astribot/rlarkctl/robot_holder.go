package rlarkctl

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/spf13/cobra"
)

// handoverPoll is how often a handover or power change is checked; one robot takes a few seconds.
const handoverPoll = 500 * time.Millisecond

// handover holds the flags of robot takeover and return.
type handover struct {
	holder, namespace string
	timeout           time.Duration
	noWait, offline   bool
}

// robotHolder takes robots over from their vendor's software, or returns them, and waits until they have changed hands.
func (o *options) robotHolder(verb, holder string, list operation) *cobra.Command {
	h := &handover{holder: holder}
	short, what := "Take robots over from their vendor's software", "Any open vendor teleoperation session is ended and restarted when the robots are returned, so make sure nobody is using them. Motors and driver are left as they are."
	if holder == "vendor" {
		short, what = "Return robots to their vendor's software", "RLark stops its node on each robot, and a robot held by a Run is refused. Motors and driver are left as they are, and the vendor teleoperation that was open is restarted."
	}
	cmd := &cobra.Command{
		Use: verb + " <name...>", Short: short + " and wait until they have changed hands", Long: short + " and wait until they have changed hands.\n" + what,
		RunE: o.api(func(cmd *cobra.Command, c *client, args []string) error {
			targets, err := o.pick(cmd.Context(), c, list, url.Values{"namespace": {h.namespace}}, args)
			if err != nil {
				return err
			}
			if err := o.confirm(cmd, short+":"+shown(targets)+"\n"+what); err != nil {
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
	if holder == "vendor" {
		cmd.Flags().BoolVar(&h.offline, "offline", false, "Return robots that do not answer now; the on-robot steps of the return run when each answers again")
	}
	return cmd
}

// hold asks for the robot's holder and waits until its Node and its machine have changed hands.
func (h *handover) hold(cmd *cobra.Command, c *client, machines *machineCache, target picked) error {
	ctx := cmd.Context()
	place, err := c.place(ctx, target.name, cmp.Or(h.namespace, target.namespace), "")
	if err != nil {
		return err
	}
	// A problem of the operation that stopped stays until the station-controller starts the new one.
	before, err := machines.machine(ctx, target.name, place["@cluster"])
	if err != nil {
		return err
	}
	stopped := ""
	if text(before, "problem") != "" {
		stopped = text(before, "operation")
	}
	body := map[string]any{"holder": h.holder}
	if h.offline {
		body["offline"] = true
	}
	address := withQuery(nodes+"/"+url.PathEscape(target.name)+"/robot-holder", url.Values{"namespace": {place["@namespace"]}})
	if _, err := c.call(ctx, http.MethodPut, address, body); err != nil {
		return err
	}
	say(cmd, target.name, "asked for")
	if h.noWait {
		return nil
	}
	return h.await(cmd, c, machines, target.name, place, stopped)
}

// await waits until the machine and the Node at place have the holder; stopped is an earlier operation, whose problem
// is not of this one.
func (h *handover) await(cmd *cobra.Command, c *client, machines *machineCache, name string, place map[string]string, stopped string) error {
	ctx := cmd.Context()
	path := withQuery(nodes+"/"+url.PathEscape(name), url.Values{"namespace": {place["@namespace"]}})
	last := ""
	return pollEvery(ctx, h.timeout, handoverPoll, func() (bool, error) {
		machine, err := machines.machine(ctx, name, place["@cluster"])
		if err != nil {
			return false, unlessRetryable(err)
		}
		if text(machine, "phase") == "Admitted" {
			if stopped != "" && text(machine, "operation") == stopped {
				return false, nil
			}
			if text(machine, "problem") != "" {
				return false, fmt.Errorf("stopped: %s %s (the same command tries again)", text(machine, "problem"), text(machine, "message"))
			}
			if stage := cmp.Or(text(machine, "join.stage"), "started"); stage != last {
				last = stage
				say(cmd, name, stage)
			}
			return false, nil
		}
		node, err := c.call(ctx, http.MethodGet, path, nil)
		if err != nil {
			return false, unlessRetryable(err)
		}
		if text(node, "metadata.labels[rlark.io/robot-holder]") != h.holder || text(machine, "holder") != h.holder {
			return false, nil
		}
		say(cmd, name, "held by "+h.holder)
		return true, nil
	})
}

// machineCache shares one read of the machine list between the robots being waited for. A read is reused for half a
// poll, so a wait right after a read does not see a change a whole poll late.
type machineCache struct {
	c       *client
	reading sync.Mutex
	rows    []any
	readAt  time.Time
}

// machine returns the site's machine record for a node in a cluster.
func (m *machineCache) machine(ctx context.Context, node, cluster string) (any, error) {
	m.reading.Lock()
	defer m.reading.Unlock()
	if time.Since(m.readAt) >= handoverPoll/2 {
		answer, err := m.c.call(ctx, http.MethodGet, "/api/v1/station/machines", nil)
		if err != nil {
			return nil, err
		}
		m.rows, _ = items(answer)
		m.readAt = time.Now()
	}
	rows := where(m.rows, map[string]string{"node_name": node, "cluster_id": cluster})
	if len(rows) != 1 {
		return nil, fmt.Errorf("%d machines are this node", len(rows))
	}
	return rows[0], nil
}
