package rlarkctl

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
)

const powerStateLabel, powerDesiredLabel = "metadata.labels[rlark.io/power-state]", "metadata.labels[rlark.io/power-desired]"

// desiredPower returns the power-desired label that the console button for action sets, given the current label
// ("" means ready).
func desiredPower(action, desired string) string {
	switch {
	case action == "driver-on":
		return "ready"
	case action == "off", desired == "off" && action == "driver-off":
		return "off"
	case action == "driver-off", desired == "off", desired == "powered":
		return "powered"
	}
	return "ready"
}

// robotRef and robotResult are the Gateway's types for one robot in a batch request and its result.
type robotRef struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

type robotResult struct {
	robotRef
	Status int    `json:"status"`
	Reason string `json:"reason"`
}

// batch sends one request for several robots and returns the robots the Gateway accepted.
func (c *client) batch(ctx context.Context, method, path string, body map[string]any, robots []robotRef) (done map[robotRef]bool, failed error) {
	body["robots"] = robots
	answer, err := c.call(ctx, method, crds+"robots/"+path, body)
	if err != nil {
		return nil, err
	}
	data, _ := json.Marshal(answer)
	var results []robotResult
	if err := json.Unmarshal(data, &results); err != nil {
		return nil, fmt.Errorf("the answer is not a list of robots: %w", err)
	}
	done = map[robotRef]bool{}
	for _, result := range results {
		if result.Status/100 == 2 {
			done[result.robotRef] = true
		} else {
			failed = errors.Join(failed, fmt.Errorf("%s: HTTP %d: %s", result.Name, result.Status, result.Reason))
		}
	}
	return done, failed
}

// poweredRobot tracks one robot during robot power: the state it should reach, whether the Gateway accepted the
// request (waited), and the state and waiting reason it last reported.
type poweredRobot struct {
	robotRef
	desired, state, waiting string
	waited                  bool
}

// robotNode returns the robot's row from a list of Nodes, or nil when it is missing.
func robotNode(rows []any, robot robotRef) any {
	rows, _ = selected(rows, []string{"metadata.name=" + robot.Name, "metadata.namespace=" + robot.Namespace})
	if len(rows) == 0 {
		return nil
	}
	return rows[0]
}

func say(cmd *cobra.Command, name, what string) {
	fmt.Fprintf(cmd.OutOrStdout(), "%s %s: %s\n", time.Now().Format(time.TimeOnly), name, what)
}

// setPower sends the requests for action in parallel, one per target power state, and marks the robots the Gateway
// accepted as waited for.
func (c *client) setPower(cmd *cobra.Command, action string, robots []*poweredRobot) error {
	rows, err := c.rows(cmd.Context(), nodes)
	if err != nil {
		return err
	}
	byDesired := map[string][]*poweredRobot{}
	for _, robot := range robots {
		node := robotNode(rows, robot.robotRef)
		robot.desired = desiredPower(action, text(node, powerDesiredLabel))
		say(cmd, robot.Name, "is "+cmp.Or(text(node, powerStateLabel), "unreported")+", wanted "+robot.desired)
		byDesired[robot.desired] = append(byDesired[robot.desired], robot)
	}
	var group sync.WaitGroup
	var collecting sync.Mutex
	var failed error
	for desired, same := range byDesired {
		group.Go(func() {
			var refs []robotRef
			for _, robot := range same {
				refs = append(refs, robot.robotRef)
			}
			done, err := c.batch(cmd.Context(), http.MethodPut, "power", map[string]any{"desired": desired}, refs)
			for _, robot := range same {
				robot.waited = done[robot.robotRef]
			}
			collecting.Lock()
			defer collecting.Unlock()
			failed = errors.Join(failed, err)
		})
	}
	group.Wait()
	return failed
}

// awaitPower polls the Nodes until every accepted robot reports its target power state.
func (c *client) awaitPower(cmd *cobra.Command, robots []*poweredRobot, timeout time.Duration) error {
	robots = slices.DeleteFunc(robots, func(robot *poweredRobot) bool { return !robot.waited })
	if len(robots) == 0 {
		return nil
	}
	ended := pollEvery(cmd.Context(), timeout, handoverPoll, func() (bool, error) {
		answer, err := c.list(cmd.Context(), nodes, nil)
		if err != nil {
			return false, unlessRetryable(err)
		}
		rows, _ := items(answer)
		robots = slices.DeleteFunc(robots, func(robot *poweredRobot) bool {
			node := robotNode(rows, robot.robotRef)
			robot.state = text(node, powerStateLabel)
			var power struct{ Waiting string }
			_ = json.Unmarshal([]byte(text(node, "metadata.annotations[rlark.io/power]")), &power)
			if power.Waiting != "" && power.Waiting != robot.waiting {
				say(cmd, robot.Name, power.Waiting)
			}
			robot.waiting = power.Waiting
			if robot.state == robot.desired {
				say(cmd, robot.Name, "is "+robot.state)
			}
			return robot.state == robot.desired
		})
		return len(robots) == 0, nil
	})
	var failed error
	for _, robot := range robots {
		failed = errors.Join(failed, fmt.Errorf("%s: unconfirmed, it reports %s (%s): %w", robot.Name, cmp.Or(robot.state, "nothing"), cmp.Or(robot.waiting, "no reason given"), ended))
	}
	return failed
}

// robotStopMove stops home movements in one request. With --namespace it reads nothing first; otherwise it reads the
// Nodes to find each namespace, and a robot that is not found does not block the others.
func (o *options) robotStopMove(list operation) *cobra.Command {
	var namespace string
	cmd := &cobra.Command{
		Use: "stop-move <name...>", Short: "Stop home movements; nothing here starts one",
		Long: "Stop home movements; nothing here starts one.\n\nPOST " + crds + "robots/pose\nIt does not ask first: it only ends a movement, and at once.",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			targets, err := o.pick(cmd.Context(), c, list, url.Values{"namespace": {namespace}}, args)
			if err != nil {
				return err
			}
			var robots []robotRef
			var failed []error
			for _, target := range targets {
				in := cmp.Or(target.namespace, namespace)
				if in == "" {
					rows, err := c.rows(cmd.Context(), nodes)
					if err == nil {
						var node any
						node, err = nodeNamed(rows, target.name, "")
						in = text(node, "metadata.namespace")
					}
					if err != nil {
						failed = append(failed, err)
						continue
					}
				}
				robots = append(robots, robotRef{in, target.name})
			}
			if len(robots) == 0 {
				return errors.Join(failed...)
			}
			done, err := c.batch(cmd.Context(), http.MethodPost, "pose", map[string]any{"action": "stop"}, robots)
			for _, robot := range robots {
				if done[robot] {
					say(cmd, robot.Name, "stopped")
				}
			}
			if err != nil {
				failed = append(failed, fmt.Errorf("not confirmed, press the emergency stop: %w", err))
			}
			return errors.Join(failed...)
		},
	}
	o.selectFlag(cmd)
	namespaceFlag(cmd, &namespace)
	return cmd
}

func namespaceFlag(cmd *cobra.Command, namespace *string) {
	cmd.Flags().StringVar(namespace, "namespace", "", "The namespace of the Nodes (default: the Node's; needed for a name two clusters have)")
}

// robotPower sets the power robots are wanted to have and waits until they report it, as the console's button does.
func (o *options) robotPower(list operation) *cobra.Command {
	var namespace string
	var timeout time.Duration
	cmd := &cobra.Command{
		Use: "power <on|driver-on|driver-off|off> <name...>", Short: "Power robots on or off, start or stop their driver, and wait until they report it",
		Long: `Power robots on or off, start or stop their driver, and wait until they report it. off stops the driver first, under
which the arms sink slowly, and takes the power once they have sunk (the node profile's S1U_DRIVER_STOP_SECONDS, 15 s
on an S1U; the robot's power service does both). Nothing moves the robot otherwise.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			action := args[0]
			what, ok := map[string]string{"on": "Power on", "driver-on": "Power on and start the driver of", "driver-off": "Stop the driver of (the arms come down)", "off": "Stop the driver of (the arms come down), then power off"}[action]
			if !ok {
				return fmt.Errorf("%q is not on, driver-on, driver-off or off", action)
			}
			c, err := o.client()
			if err != nil {
				return err
			}
			targets, err := o.pick(cmd.Context(), c, list, url.Values{"namespace": {namespace}}, args[1:])
			if err != nil {
				return err
			}
			if err := o.confirm(cmd, what+":"+shown(targets)); err != nil {
				return err
			}
			var robots []*poweredRobot
			var failed []error
			for _, target := range targets {
				place, err := c.place(cmd.Context(), target.name, cmp.Or(namespace, target.namespace), "")
				if err != nil {
					failed = append(failed, err)
					continue
				}
				robots = append(robots, &poweredRobot{robotRef: robotRef{place["@namespace"], target.name}})
			}
			failed = append(failed, c.setPower(cmd, action, robots), c.awaitPower(cmd, robots, timeout))
			return errors.Join(failed...)
		},
	}
	o.selectFlag(cmd)
	namespaceFlag(cmd, &namespace)
	cmd.Flags().DurationVar(&timeout, "timeout", 90*time.Second, "How long a robot may take")
	return cmd
}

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
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			targets, err := o.pick(cmd.Context(), c, list, url.Values{"namespace": {h.namespace}}, args)
			if err != nil {
				return err
			}
			if err := o.confirm(cmd, short+":"+shown(targets)+"\n"+what); err != nil {
				return err
			}
			machines := &machineCache{c: c}
			return atOnce(cmd, targets, func(target picked) error { return h.hold(cmd, c, machines, target) })
		},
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
	path := nodes + "/" + url.PathEscape(target.name)
	query := url.Values{"namespace": {place["@namespace"]}}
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
	if _, err := c.call(ctx, http.MethodPut, withQuery(path+"/robot-holder", query), body); err != nil {
		return err
	}
	say(cmd, target.name, "asked for")
	if h.noWait {
		return nil
	}
	last := ""
	return pollEvery(ctx, h.timeout, handoverPoll, func() (bool, error) {
		machine, err := machines.machine(ctx, target.name, place["@cluster"])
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
				say(cmd, target.name, stage)
			}
			return false, nil
		}
		node, err := c.call(ctx, http.MethodGet, withQuery(path, query), nil)
		if err != nil {
			return false, unlessRetryable(err)
		}
		if text(node, "metadata.labels[rlark.io/robot-holder]") != h.holder || text(machine, "holder") != h.holder {
			return false, nil
		}
		say(cmd, target.name, "held by "+h.holder)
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
	rows, _ := selected(m.rows, []string{"node_name=" + node, "cluster_id=" + cluster})
	if len(rows) != 1 {
		return nil, fmt.Errorf("%d machines are this node", len(rows))
	}
	return rows[0], nil
}

// robotReboot requests a whole-machine restart like the console does. It writes a one-shot label that the robot's node
// tuner acts on under its own safety checks, and only if the Node still matches the Station record and has no pending
// request.
func (o *options) robotReboot() *cobra.Command {
	var namespace string
	var timeout time.Duration
	cmd := &cobra.Command{
		Use: "reboot <name>", Short: "Restart a robot's whole machine and wait until it has booted", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, name := cmd.Context(), args[0]
			c, err := o.client()
			if err != nil {
				return err
			}
			place, err := c.place(ctx, name, namespace, "")
			if err != nil {
				return err
			}
			path := withQuery(nodes+"/"+url.PathEscape(name), url.Values{"namespace": {place["@namespace"]}})
			record, err := c.call(ctx, http.MethodGet, withQuery("/api/v1/station/stations/"+url.PathEscape(name), url.Values{"cluster_id": {place["@cluster"]}}), nil)
			if err != nil {
				return err
			}
			node, err := c.call(ctx, http.MethodGet, path, nil)
			if err != nil {
				return err
			}
			uid := text(record, "spec.nodeUID")
			if uid == "" || text(node, "status.kubernetesNodeUID") != uid {
				return errors.New("the Node of that name is not the machine of the site's record: nothing was asked for")
			}
			if request := text(node, "metadata.labels[rlark.io/restart-request]"); request != "" {
				if phase, why := restartPhase(node, request); phase != "done" && phase != "failed" {
					return fmt.Errorf("restart %s is not over (%s %s)", request, phase, why)
				}
			}
			if err := o.confirm(cmd, "Restart the whole machine "+name+": its driver stops, the arms come down, the power goes off, and it boots again. A Run that holds it makes it wait."); err != nil {
				return err
			}
			request := "ctl-" + uuid.NewString()[:13]
			// With the version that was checked: another change of the Node meanwhile makes it 409.
			if _, err := c.call(ctx, http.MethodPatch, path, map[string]any{"metadata": map[string]any{
				"labels": map[string]string{"rlark.io/restart-request": request}, "resourceVersion": text(node, "metadata.resourceVersion"),
			}}); err != nil {
				return err
			}
			last := ""
			return poll(ctx, timeout, func() (bool, error) {
				node, err := c.call(ctx, http.MethodGet, path, nil)
				if err != nil {
					return false, unlessRetryable(err)
				}
				if text(node, "status.kubernetesNodeUID") != uid {
					return false, errors.New("the Node of that name is another machine now")
				}
				phase, why := restartPhase(node, request)
				if said := strings.TrimSpace(phase + " " + why); said != last {
					last = said
					fmt.Fprintln(cmd.OutOrStdout(), time.Now().Format(time.TimeOnly), request, said)
				}
				if phase == "failed" {
					return false, errors.New("the restart failed")
				}
				return phase == "done", nil
			})
		},
	}
	namespaceFlag(cmd, &namespace)
	cmd.Flags().DurationVar(&timeout, "timeout", 8*time.Minute, "How long to watch it")
	return cmd
}

// restartPhase reads a restart's phase from the Node's annotations (submitted, waiting, acting, done or failed) and why.
func restartPhase(node any, request string) (phase, why string) {
	record := decode([]byte(text(node, "metadata.annotations[rlark.io/restart-request-state]")))
	maintenance := decode([]byte(text(node, "metadata.annotations[rlark.io/maintenance]")))
	maintained := text(maintenance, "of") == "request "+request
	if maintained {
		why = text(maintenance, "why")
	}
	state := text(maintenance, "state")
	report := text(node, "metadata.annotations[rlark.io/node-profile-report]")
	switch {
	case text(record, "profile") == request && text(record, "done") != "":
		return "done", "booted " + text(record, "done")
	case maintained && state == "failed":
		return "failed", why
	case text(record, "profile") == request, maintained && (state == "lowering" || state == "acting"):
		return "acting", cmp.Or(why, text(record, "said"))
	case maintained && (state == "waiting" || state == "queued"):
		return "waiting", why
	case strings.Contains(report, "restart request "+request+" refused"):
		return "failed", report
	}
	return "submitted", ""
}
