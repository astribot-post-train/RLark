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

// ExecutionJournal must durably record the start before the actuator can run.
// An unknown outcome remains executing until it is reconciled with the device.
type ExecutionJournal interface {
	Lookup(context.Context, Request) (ExecutionState, error)
	Claim(context.Context, Request) (ExecutionState, bool, error)
	Finish(context.Context, Request, ExecutionState) error
	// Forget deletes the record of a command, by the command's record name.
	Forget(context.Context, string) error
}

// LocalRobot operates the robot on the worker's own machine. CurrentUID must
// read the local Kubernetes API rather than using cached observations.
// The action methods receive the expected UID for the device-side check.
type LocalRobot interface {
	CurrentUID(context.Context) (string, error)
	Power(context.Context, string, string) error
	Pose(context.Context, string, string) error
	Restart(context.Context, string, string) error
}

type Executor struct {
	ClusterID string
	NodeName  string
	Robot     LocalRobot
	Journal   ExecutionJournal
}

func (e Executor) Execute(ctx context.Context, command Command) (ExecutionState, error) {
	if !command.Request.valid() || command.Actor == "" || e.ClusterID != command.ClusterID || e.NodeName != command.Name {
		return ExecutionRefused, ErrTarget
	}
	run := e.operation(command)
	if run == nil {
		return ExecutionRefused, errors.New("unsupported station command")
	}
	previous, err := e.Journal.Lookup(ctx, command.Request)
	if err != nil || previous != ExecutionPending {
		return previous, err
	}
	uid, err := e.Robot.CurrentUID(ctx)
	if err != nil {
		return ExecutionPending, err
	}
	if uid == "" || uid != command.NodeUID {
		return ExecutionRefused, ErrTarget
	}
	state, claimed, err := e.Journal.Claim(ctx, command.Request)
	if err != nil || !claimed {
		return state, err
	}

	// Reading the UID once more after claiming closes the race with a
	// replacement during journal I/O. The device endpoint also checks UID.
	uid, err = e.Robot.CurrentUID(ctx)
	if err != nil {
		return e.complete(ctx, command.Request, ExecutionRefused, err)
	}
	if uid == "" || uid != command.NodeUID {
		return e.complete(ctx, command.Request, ExecutionRefused, ErrTarget)
	}
	if err = run(ctx); err != nil {
		if errors.Is(err, ErrConflict) || errors.Is(err, ErrTarget) || errors.Is(err, ErrNotSent) {
			return e.complete(ctx, command.Request, ExecutionRefused, err)
		}
		// A failed response may have lost a successful physical action.
		// Keep the claim instead of retrying an outcome that is unknown.
		return ExecutionExecuting, err
	}
	return e.complete(ctx, command.Request, ExecutionSucceeded, nil)
}

func (e Executor) complete(ctx context.Context, request Request, state ExecutionState, outcome error) (ExecutionState, error) {
	if err := e.Journal.Finish(ctx, request, state); err != nil {
		return ExecutionExecuting, errors.Join(outcome, err)
	}
	return state, outcome
}

func (e Executor) operation(command Command) func(context.Context) error {
	switch command.Kind {
	case "power":
		switch command.Value {
		case "off", "powered", "ready":
			return func(ctx context.Context) error { return e.Robot.Power(ctx, command.NodeUID, command.Value) }
		}
	case "pose":
		if command.Value == "home" || command.Value == "stop" {
			return func(ctx context.Context) error { return e.Robot.Pose(ctx, command.NodeUID, command.Value) }
		}
	case "machine-restart":
		if command.Value == "" {
			return func(ctx context.Context) error { return e.Robot.Restart(ctx, command.NodeUID, command.ID) }
		}
	}
	return nil
}
