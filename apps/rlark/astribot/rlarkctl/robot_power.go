package rlarkctl

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/robotbatch"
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

// poweredRobot tracks one robot during robot power: the state it should reach, whether the Gateway accepted the
// request (waited), and the state and waiting reason it last reported.
type poweredRobot struct {
	robotbatch.Ref
	desired, state, waiting string
	waited                  bool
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
		node := robotNode(rows, robot.Ref)
		robot.desired = desiredPower(action, text(node, powerDesiredLabel))
		say(cmd, robot.Name, "is "+cmp.Or(text(node, powerStateLabel), "unreported")+", wanted "+robot.desired)
		byDesired[robot.desired] = append(byDesired[robot.desired], robot)
	}
	var group sync.WaitGroup
	var collecting sync.Mutex
	var failed error
	for desired, same := range byDesired {
		var refs []robotbatch.Ref
		for _, robot := range same {
			refs = append(refs, robot.Ref)
		}
		group.Go(func() {
			done, err := c.batch(cmd.Context(), http.MethodPut, "power", map[string]any{"desired": desired}, refs)
			for _, robot := range same {
				robot.waited = done[robot.Ref]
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
			node := robotNode(rows, robot.Ref)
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
		Use: "power <on|driver-on|driver-off|off> <name...>", Short: "Power robots on or off, start or stop their driver, and wait until they report it",
		Long: `Power robots on or off, start or stop their driver, and wait until they report it. off stops the driver first, under
which the arms sink slowly, and takes the power once they have sunk (the node profile's S1U_DRIVER_STOP_SECONDS, 15 s
on an S1U; the robot's power service does both). Nothing moves the robot otherwise.`,
		Args: cobra.MatchAll(cobra.MinimumNArgs(1), beginsWithPowerAction),
		RunE: o.api(func(cmd *cobra.Command, c *client, args []string) error {
			action := args[0]
			targets, err := o.pick(cmd.Context(), c, list, url.Values{"namespace": {namespace}}, args[1:])
			if err != nil {
				return err
			}
			if err := o.confirm(cmd, powerActions[action]+":"+shown(targets)); err != nil {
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
				robots = append(robots, &poweredRobot{Ref: robotbatch.Ref{Namespace: place["@namespace"], Name: target.name}})
			}
			failed = append(failed, c.setPower(cmd, action, robots), c.awaitPower(cmd, robots, timeout))
			return errors.Join(failed...)
		}),
	}
	o.selectFlag(cmd)
	namespaceFlag(cmd, &namespace)
	cmd.Flags().DurationVar(&timeout, "timeout", 90*time.Second, "How long a robot may take")
	return cmd
}
