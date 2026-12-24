package stationops

import (
	"context"
	"errors"
)

type ExecutionState string

const (
	ExecutionPending   ExecutionState = "pending"
	ExecutionExecuting ExecutionState = "executing"
	ExecutionSucceeded ExecutionState = "succeeded"
	ExecutionRefused   ExecutionState = "refused"
)

// ErrNotSent is an action that certainly did not reach the robot.
var ErrNotSent = errors.New("nothing was sent to the robot")

// execute writes the command's intent on the robot's Node at most once: the
// claim comes first, and a command claimed before is never written again.
func execute(ctx context.Context, journal KubernetesExecutionJournal, robot MemberRobot, command Command) error {
	intent, err := commandIntent(command, robot.IssuedAt)
	if err != nil {
		return err
	}
	// A Node that cannot be read, or is another robot by now, is found before the claim: the command stays pending.
	if _, err := robot.read(ctx, command.NodeUID); err != nil {
		return err
	}
	claimed, err := journal.Claim(ctx, command.Request)
	if err != nil || !claimed {
		return err
	}
	state := ExecutionSucceeded
	outcome := robot.write(ctx, command.NodeUID, intent)
	if outcome != nil {
		if !errors.Is(outcome, ErrConflict) && !errors.Is(outcome, ErrTarget) && !errors.Is(outcome, ErrNotSent) {
			// A failed response may have lost a successful physical action.
			// Keep the claim instead of retrying an outcome that is unknown.
			return outcome
		}
		state = ExecutionRefused
	}
	return errors.Join(outcome, journal.Finish(ctx, command.Request, state))
}
