package rlarkctl

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/robotbatch"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/spf13/cobra"
)

const powerDesiredLabel = "rlark.io/power-desired"

// desiredPower returns the power-desired label that the console button for action sets, given the current label
// ("" means ready).
func desiredPower(action, desired string) string {
	switch action {
	case "off":
		return "off"
	case "driver-on":
		return "ready"
	case "driver-off":
		if desired == "off" {
			return "off"
		}
		return "powered"
	}
	// on starts no driver that was stopped.
	if desired == "off" || desired == "powered" {
		return "powered"
	}
	return "ready"
}

// poweredRobot tracks one robot during robot power: the state it should reach, whether the Gateway accepted the
// request (waited), and the state and waiting reason it last reported.
type poweredRobot struct {
	robotbatch.Ref
	desired, state, waiting string
	waited                  bool
}

// report takes over what the robot's Node says of its power, and says what is new and when the robot has arrived.
func (r *poweredRobot) report(cmd *cobra.Command, node rlark.Node) {
	var power struct{ Waiting string }
	_ = json.Unmarshal([]byte(node.Annotations["rlark.io/power"]), &power)
	if power.Waiting != "" && power.Waiting != r.waiting {
		say(cmd, r.Name, power.Waiting)
	}
	r.state, r.waiting = node.Labels[stations.RobotPowerStateLabel], power.Waiting
	if r.state == r.desired {
		say(cmd, r.Name, "is "+r.state)
	}
}

// setPower sends the requests for action in parallel, one per target power state, and marks the robots the Gateway
// accepted as waited for.
func (c *client) setPower(cmd *cobra.Command, action string, robots []*poweredRobot) error {
	listed, err := c.knownNodes(cmd.Context())
	if err != nil {
		return err
	}
	byDesired := map[string][]*poweredRobot{}
	for _, robot := range robots {
		labels := robotNode(listed, robot.Ref).Labels
		robot.desired = desiredPower(action, labels[powerDesiredLabel])
		say(cmd, robot.Name, "is "+cmp.Or(labels[stations.RobotPowerStateLabel], "unreported")+", wanted "+robot.desired)
		byDesired[robot.desired] = append(byDesired[robot.desired], robot)
	}
	var group sync.WaitGroup
	states := slices.Collect(maps.Keys(byDesired))
	failures := make([]error, len(states))
	for i, desired := range states {
		same := byDesired[desired]
		group.Go(func() {
			var refs []robotbatch.Ref
			for _, robot := range same {
				refs = append(refs, robot.Ref)
			}
			var done map[robotbatch.Ref]bool
			done, failures[i] = c.batch(cmd.Context(), http.MethodPut, "power", object{"desired": desired}, refs)
			for _, robot := range same {
				robot.waited = done[robot.Ref]
			}
		})
	}
	group.Wait()
	return errors.Join(failures...)
}

// awaitPower polls the Nodes until every accepted robot reports its target power state.
func (c *client) awaitPower(cmd *cobra.Command, robots []*poweredRobot, timeout time.Duration) error {
	robots = slices.DeleteFunc(robots, func(robot *poweredRobot) bool { return !robot.waited })
	if len(robots) == 0 {
		return nil
	}
	ended := poll(cmd.Context(), timeout, handoverPoll, func() (bool, error) {
		listed, err := readList[rlark.Node](cmd.Context(), c, nodes, nil, items)
		if err != nil {
			return false, unlessRetryable(err)
		}
		robots = slices.DeleteFunc(robots, func(robot *poweredRobot) bool {
			robot.report(cmd, robotNode(listed, robot.Ref))
			return robot.state == robot.desired
		})
		return len(robots) == 0, nil
	})
	var failed error
	for _, robot := range robots {
		state, reason := cmp.Or(robot.state, "nothing"), cmp.Or(robot.waiting, "no reason given")
		failed = errors.Join(failed, fmt.Errorf("%s: unconfirmed, it reports %s (%s): %w", robot.Name, state, reason, ended))
	}
	return failed
}

// powerActions are what robot power does, as its question says it.
var powerActions = map[string]string{
	"on":         "Power on",
	"driver-on":  "Power on and start the driver of",
	"driver-off": "Stop the driver of (the arms come down)",
	"off":        "Stop the driver of (the arms come down), then power off",
}

func beginsWithPowerAction(_ *cobra.Command, args []string) error {
	if _, ok := powerActions[args[0]]; !ok {
		return fmt.Errorf("%q is not on, driver-on, driver-off or off", args[0])
	}
	return nil
}

// robotPower sets the power robots are wanted to have and waits until they report it, as the console's button does.
func (o *options) robotPower(list operation) *cobra.Command {
	var namespace string
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "power <on|driver-on|driver-off|off> <name...>",
		Short: "Power robots on or off, start or stop their driver, and wait until they report it",
		Long: `Power robots on or off, start or stop their driver, and wait until they report it. off stops the driver first, under
which the arms sink slowly, and takes the power once they have sunk (the node profile's S1U_DRIVER_STOP_SECONDS, 15 s
on an S1U; the robot's power service does both). Nothing moves the robot otherwise.`,
		Args: cobra.MatchAll(cobra.MinimumNArgs(1), beginsWithPowerAction),
		RunE: o.api(func(cmd *cobra.Command, c *client, args []string) error {
			action := args[0]
			targets, err := o.agree(cmd, c, list, url.Values{"namespace": {namespace}}, args[1:], powerActions[action], "")
			if err != nil {
				return err
			}
			return c.power(cmd, action, targets, namespace, timeout)
		}),
	}
	o.selectFlag(cmd)
	namespaceFlag(cmd, &namespace)
	cmd.Flags().DurationVar(&timeout, "timeout", 90*time.Second, "How long a robot may take")
	return cmd
}

// power does action on the robots that are found and waits for them; one that is not does not keep the others from it.
func (c *client) power(cmd *cobra.Command, action string, targets []picked, namespace string, timeout time.Duration) error {
	found, failed := robotRefs(targets, func(target picked) (string, error) {
		at, err := c.place(cmd.Context(), target.name, cmp.Or(namespace, target.namespace), "")
		return at.namespace, err
	})
	robots := make([]*poweredRobot, len(found))
	for i, robot := range found {
		robots[i] = &poweredRobot{Ref: robot}
	}
	refused := c.setPower(cmd, action, robots)
	return errors.Join(failed, refused, c.awaitPower(cmd, robots, timeout))
}
