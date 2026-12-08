package rlarkctl

import (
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

// desiredPower is what a button of the console wants, of a robot that is wanted desired now (not reported: ready).
func desiredPower(action, desired string) string {
	switch {
	case action == "driver-on":
		return "ready"
	case action == "off", desired == "off" && action == "driver-off":
		return "off"
	case action == "driver-off", desired == "off":
		return "powered"
	case desired == "powered":
		return "powered"
	}
	return "ready"
}

// robotRef and robotResult are the Gateway's: a robot of a batch, and what became of it.
type robotRef struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

type robotResult struct {
	robotRef
	Status int    `json:"status"`
	Reason string `json:"reason"`
}

// batch asks for one thing of several robots in one request. done are those that were not refused.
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

// poweredRobot is a robot that robot power waits for: wanted desired once the Gateway took it, over when it reports it.
type poweredRobot struct {
	robotRef
	desired, state, waiting string
	waited                  bool
}

// robotNode is a robot's row of a list of Nodes; nil when it is not in it.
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

// setPower asks for the power action means for each robot, in one request for each power that is asked for, all sent
// at once. The robots the Gateway took are waited for.
func (c *client) setPower(cmd *cobra.Command, action string, robots []*poweredRobot) error {
	rows, err := c.rows(cmd.Context(), nodes)
	if err != nil {
		return err
	}
	byDesired := map[string][]*poweredRobot{}
	for _, robot := range robots {
		node := robotNode(rows, robot.robotRef)
		robot.desired = desiredPower(action, text(node, powerDesiredLabel))
		say(cmd, robot.Name, "is "+firstOf(text(node, powerStateLabel), "unreported")+", wanted "+robot.desired)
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

// awaitPower reads the Nodes until every robot waited for reports the power it is wanted to have.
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
		failed = errors.Join(failed, fmt.Errorf("%s: unconfirmed, it reports %s (%s): %w", robot.Name, firstOf(robot.state, "nothing"), firstOf(robot.waiting, "no reason given"), ended))
	}
	return failed
}

// robotStopMove stops home movements, all in one request. With the names and their namespace given it reads nothing
// first, without the namespace only the Nodes; a robot that is not found keeps no other from being stopped.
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
			readNodes := sync.OnceValues(func() ([]any, error) { return c.rows(cmd.Context(), nodes) })
			var robots []robotRef
			var failed []error
			for _, target := range targets {
				in := firstOf(target.namespace, namespace)
				if in == "" {
					rows, err := readNodes()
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

// robotPower sets the power robots are wanted to have and waits until they report it. The order is the robot's power
// service's: the driver stops first and the motors go off once the arms have sunk (the node profile's
// S1U_DRIVER_STOP_SECONDS after it, 10 s on an S1U), as with the console's button.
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
				place, err := c.place(cmd.Context(), target.name, firstOf(namespace, target.namespace), "")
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

// handoverPoll is how often a change of hands or of power is looked at: one robot's takes seconds.
const handoverPoll = 500 * time.Millisecond

// robotHolder takes robots over from their vendor's software, or returns them, and waits until they have changed hands.
func (o *options) robotHolder(verb, holder string, list operation) *cobra.Command {
	var namespace string
	var timeout time.Duration
	var noWait, offline bool
	short, what := "Take robots over from their vendor's software", "It ends the vendor's teleoperation that is open (started again at the return): make sure nobody uses the robots. Motors and driver stay as they are."
	if holder == "vendor" {
		short, what = "Return robots to their vendor's software", "RLark's node is stopped on them; a Run that holds one refuses it. Motors and driver stay as they are, and the teleoperation that was open starts again."
	}
	cmd := &cobra.Command{
		Use: verb + " <name...>", Short: short + " and wait until they have changed hands", Long: short + " and wait until they have changed hands.\n" + what,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			targets, err := o.pick(cmd.Context(), c, list, url.Values{"namespace": {namespace}}, args)
			if err != nil {
				return err
			}
			if err := o.confirm(cmd, short+":"+shown(targets)+"\n"+what); err != nil {
				return err
			}
			// The robots' waits share one read of the machines. It is kept for half a poll, so a wait that comes just after
			// a read does not see the change a whole poll late.
			var reading sync.Mutex
			var machines any
			var readAt time.Time
			listMachines := func(ctx context.Context) (any, error) {
				reading.Lock()
				defer reading.Unlock()
				if time.Since(readAt) < handoverPoll/2 {
					return machines, nil
				}
				answer, err := c.call(ctx, http.MethodGet, "/api/v1/station/machines", nil)
				if err != nil {
					return nil, err
				}
				machines, readAt = answer, time.Now()
				return answer, nil
			}
			return atOnce(cmd, targets, func(target picked) error {
				ctx := cmd.Context()
				place, err := c.place(ctx, target.name, firstOf(namespace, target.namespace), "")
				if err != nil {
					return err
				}
				path := nodes + "/" + url.PathEscape(target.name)
				query := url.Values{"namespace": {place["@namespace"]}}
				readMachine := func() (any, error) {
					answer, err := listMachines(ctx)
					if err != nil {
						return nil, err
					}
					rows, _ := items(answer)
					rows, _ = selected(rows, []string{"node_name=" + target.name, "cluster_id=" + place["@cluster"]})
					if len(rows) != 1 {
						return nil, fmt.Errorf("%d machines are this node", len(rows))
					}
					return rows[0], nil
				}
				// A problem of the operation that stopped stays until the station-controller starts the new one.
				before, err := readMachine()
				if err != nil {
					return err
				}
				stopped := ""
				if text(before, "problem") != "" {
					stopped = text(before, "operation")
				}
				body := map[string]any{"holder": holder}
				if offline {
					body["offline"] = true
				}
				if _, err := c.call(ctx, http.MethodPut, withQuery(path+"/robot-holder", query), body); err != nil {
					return err
				}
				say(cmd, target.name, "asked for")
				if noWait {
					return nil
				}
				last := ""
				return pollEvery(ctx, timeout, handoverPoll, func() (bool, error) {
					machine, err := readMachine()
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
						if stage := firstOf(text(machine, "join.stage"), "started"); stage != last {
							last = stage
							say(cmd, target.name, stage)
						}
						return false, nil
					}
					node, err := c.call(ctx, http.MethodGet, withQuery(path, query), nil)
					if err != nil {
						return false, unlessRetryable(err)
					}
					if text(node, "metadata.labels[rlark.io/robot-holder]") != holder || text(machine, "holder") != holder {
						return false, nil
					}
					say(cmd, target.name, "held by "+holder)
					return true, nil
				})
			})
		},
	}
	o.selectFlag(cmd)
	namespaceFlag(cmd, &namespace)
	cmd.Flags().DurationVar(&timeout, "timeout", 30*time.Minute, "How long a robot may take")
	cmd.Flags().BoolVar(&noWait, "no-wait", false, "Ask for it only")
	if holder == "vendor" {
		cmd.Flags().BoolVar(&offline, "offline", false, "For robots that do not answer: they leave RLark and are the vendor's now; what a return does on a robot is done once it answers again")
	}
	return cmd
}

// robotReboot asks for a whole-machine restart as the console does: a one-shot label the robot's node tuner acts on,
// once and under its own guards, written only if the Node is still the machine of the site's record and has no request.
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

// restartPhase is where a restart stands by the Node's records: submitted, waiting, acting, done or failed, and why.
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
		return "acting", firstOf(why, text(record, "said"))
	case maintained && (state == "waiting" || state == "queued"):
		return "waiting", why
	case strings.Contains(report, "restart request "+request+" refused"):
		return "failed", report
	}
	return "submitted", ""
}

// nodeRemove takes nodes out of their clusters, as the console's dialog: what stops is said first, and the instance
// is the one the site's record verified.
func (o *options) nodeRemove(list operation) *cobra.Command {
	var clusterID string
	var noWait bool
	var timeout time.Duration
	cmd := &cobra.Command{
		Use: "remove <name...>", Short: "Remove nodes from their clusters and wait: power off (a robot), drain, leave the tunnel, reset, delete",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, err := o.client()
			if err != nil {
				return err
			}
			listed := url.Values{}
			if clusterID != "" {
				namespace, err := c.clusterNamespace(ctx, clusterID)
				if err != nil {
					return err
				}
				listed.Set("namespace", namespace)
			}
			targets, err := o.pick(ctx, c, list, listed, args)
			if err != nil {
				return err
			}
			type removal struct {
				picked
				cluster, uid string
			}
			var removals []removal
			what := "Remove:"
			pods, err := c.rows(ctx, crds+"pods")
			if err != nil {
				return err
			}
			for _, target := range targets {
				name, namespace := target.name, listed.Get("namespace")
				r := removal{picked: target, cluster: clusterID}
				if clusterID == "" {
					place, err := c.place(ctx, name, target.namespace, "")
					if err != nil {
						return err
					}
					r.cluster, namespace = place["@cluster"], place["@namespace"]
				}
				answer, err := c.list(ctx, "/api/v1/station/stations", url.Values{"cluster_id": {r.cluster}})
				if err != nil {
					return err
				}
				records, _ := items(answer)
				records, _ = selected(records, []string{"metadata.name=" + name, "metadata.namespace=" + namespace, "spec.retired!=true", "status.node.state!=Conflict"})
				if len(records) == 1 {
					r.uid = text(records[0], "spec.nodeUID")
				}
				what += "\n  " + r.name + " of " + r.cluster
				if r.uid == "" {
					what += " (by its name: RLark has no verified instance of it)"
				}
				running, _ := selected(pods, []string{"status.node=" + name, "metadata.namespace=" + namespace, "status.phase!=Succeeded", "status.phase!=Failed"})
				for _, pod := range running {
					what += "\n    stops " + firstOf(text(pod, "spec.taskName"), text(pod, "metadata.name"))
				}
				removals = append(removals, r)
			}
			if err := o.confirm(cmd, what+"\nA robot is powered off first (the arms come down); the machines are reset."); err != nil {
				return err
			}
			return inTurn(removals, func(r removal) error {
				body := map[string]string{"cluster_id": r.cluster, "request_id": "remove-" + uuid.NewString(), "action": "Remove", "node_name": r.name}
				if r.uid != "" {
					body["node_uid"] = r.uid
				}
				operation, err := c.call(ctx, http.MethodPost, "/api/v1/station/node-operations", body)
				if err != nil {
					return err
				}
				fmt.Fprintln(cmd.OutOrStdout(), r.name, text(operation, "metadata.name"))
				if noWait {
					return nil
				}
				path := withQuery("/api/v1/station/node-operations/"+url.PathEscape(text(operation, "metadata.name")), url.Values{"cluster_id": {r.cluster}})
				return c.follow(cmd, waitFor{field: "status.phase", done: nodeOpDone, failed: nodeOpBad}, path, nil, timeout)
			})
		},
	}
	o.selectFlag(cmd)
	cmd.Flags().StringVar(&clusterID, "cluster-id", "", "The nodes' cluster (default: the Node's; needed for a name RLark has no Node of)")
	cmd.Flags().BoolVar(&noWait, "no-wait", false, "Ask for it only")
	cmd.Flags().DurationVar(&timeout, "timeout", 30*time.Minute, "How long each may take")
	return cmd
}

const siteNetwork = "/api/v1/station/site-network"

// networkRelay turns the relaying of a public hub on or off: the declared nodes are read, changed and written whole,
// and a change by another meanwhile refuses it.
func (o *options) networkRelay() *cobra.Command {
	return &cobra.Command{
		Use: "relay <cluster> <node> <on|off>", Short: "Turn a public hub's relaying on or off", Args: cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			if args[2] != "on" && args[2] != "off" {
				return fmt.Errorf("%q is not on or off", args[2])
			}
			c, err := o.client()
			if err != nil {
				return err
			}
			spec, err := c.call(cmd.Context(), http.MethodGet, siteNetwork+"/spec", nil)
			if err != nil {
				return err
			}
			declared, _ := lookup(spec, "nodes").([]any)
			found, _ := selected(declared, []string{"clusterID=" + args[0], "nodeName=" + args[1]})
			if len(found) != 1 {
				return fmt.Errorf("the site network declares %d nodes %s of %s", len(found), args[1], args[0])
			}
			endpoints, _ := lookup(found[0], "endpoints").([]any)
			if public, _ := selected(endpoints, []string{"scope=Public"}); len(public) == 0 {
				return errors.New("that node has no public endpoint")
			}
			if err := o.confirm(cmd, "Turn the relaying of "+args[1]+" of "+args[0]+" "+args[2]+": links through it change."); err != nil {
				return err
			}
			found[0].(map[string]any)["relay"] = args[2] == "on"
			_, err = c.call(cmd.Context(), http.MethodPut, siteNetwork+"/spec", map[string]any{"resourceVersion": lookup(spec, "resourceVersion"), "nodes": declared})
			return err
		},
	}
}

// networkDiscovery replaces a site's discovery settings, of the version that was read.
func (o *options) networkDiscovery() *cobra.Command {
	var data, file string
	var off bool
	cmd := &cobra.Command{
		Use: "discovery <site>", Short: "Replace a site's discovery settings (--data or --file; of network get), or --off", Args: cobra.ExactArgs(1),
		Example: `  rlarkctl network discovery <site> -d '{"enabled":true,"ranges":["10.0.0.0/24"],"intervalSeconds":60,"from":{"clusterID":"<cluster>","nodeName":"<hub>"}}'`,
		RunE: func(cmd *cobra.Command, args []string) error {
			settings, err := readBody(cmd, data, file)
			if err != nil {
				return err
			}
			what := "Take away"
			if !off {
				if what = "Replace"; settings == nil {
					return errors.New("give the settings, or --off to take them away")
				}
			}
			c, err := o.client()
			if err != nil {
				return err
			}
			network, err := c.call(cmd.Context(), http.MethodGet, siteNetwork, nil)
			if err != nil {
				return err
			}
			shown, _ := json.Marshal(settings)
			if err := o.confirm(cmd, what+" the discovery settings of "+args[0]+": "+string(shown)); err != nil {
				return err
			}
			body := map[string]any{"resourceVersion": lookup(network, "resourceVersion"), "discovery": nil}
			if settings != nil {
				body["discovery"] = settings
			}
			_, err = c.call(cmd.Context(), http.MethodPut, siteNetwork+"/sites/"+url.PathEscape(args[0])+"/discovery", body)
			return err
		},
	}
	cmd.Flags().StringVarP(&data, "data", "d", "", "The settings, JSON or YAML")
	cmd.Flags().StringVarP(&file, "file", "f", "", "A file with the settings (-: standard input)")
	cmd.Flags().BoolVar(&off, "off", false, "Take the settings away")
	cmd.MarkFlagsMutuallyExclusive("data", "file", "off")
	cmd.MarkFlagsOneRequired("data", "file", "off")
	return cmd
}
