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

// ExecutionJournal must durably record the start before the robot's Node is written.
// An unknown outcome remains executing until it is reconciled with the device.
type ExecutionJournal interface {
	Lookup(context.Context, Request) (ExecutionState, error)
	// Claim records the start of a command, or says that another delivery already did.
	Claim(context.Context, Request) (claimed bool, err error)
	// Finish records the end of a claimed command: ExecutionSucceeded or ExecutionRefused.
	Finish(context.Context, Request, ExecutionState) error
	// Forget deletes the record of a command, by the command's record name.
	Forget(context.Context, string) error
}

// execute writes the command's intent on the robot's Node at most once: the
// claim comes first, and a command claimed before is never written again.
func execute(ctx context.Context, journal ExecutionJournal, robot MemberRobot, command Command) error {
	intent, err := commandIntent(command, robot.IssuedAt)
	if err != nil {
		return err
	}
	// A Node that cannot be read, or is another robot by now, is found before the claim: the command stays pending.
	node, err := robot.read(ctx)
	if err != nil {
		return err
	}
	if string(node.UID) != command.NodeUID {
		return ErrTarget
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
