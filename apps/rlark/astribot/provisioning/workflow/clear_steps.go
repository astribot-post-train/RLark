package workflow

import (
	"context"
	"fmt"
	"net/http"

	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// clearSteps are what the clear of a making or a join has done so far, a line a step: they are answered also when it
// stops on the way.
type clearSteps []string

func (s *clearSteps) did(format string, args ...any) {
	*s = append(*s, fmt.Sprintf(format, args...))
}

// machineClear puts the machine of a making or a join back.
type machineClear struct {
	address string
	dial    func(context.Context) (provisioning.Machine, error)
	// nothingBegun says that the run had begun nothing on the machine, stillThere what it left on one that is not put back.
	nothingBegun, stillThere string
	// undo takes away what the run made on the machine, and says so; nil when it had begun nothing there.
	undo func(provisioning.Machine) (string, error)
}

// run undoes what the run did on the machine and takes RLark's login key off it. An untouched machine is only told of.
func (m machineClear) run(ctx context.Context, untouched bool, steps *clearSteps) error {
	switch {
	case untouched && m.undo == nil:
		steps.did("machine %s untouched (no password, or gone): %s; "+
			"RLark's login key may be in root's authorized_keys", m.address, m.nothingBegun)
		return nil
	case untouched:
		steps.did("machine %s untouched (no password, or gone): %s", m.address, m.stillThere)
		return nil
	}
	machine, err := m.dial(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = machine.Close() }()
	done := "removed RLark's login key; " + m.nothingBegun + ", and its installer stays"
	if m.undo != nil {
		if done, err = m.undo(machine); err != nil {
			return err
		}
		done += "; the tunnel key and installer stay on the machine"
	}
	if err := provisioning.ForgetLoginKey(ctx, machine); err != nil {
		return err
	}
	steps.did("machine %s: %s", m.address, done)
	return nil
}

// clearStoppedStatus is the HTTP status of a clear that err stopped.
func clearStoppedStatus(err error) int {
	if apierrors.IsConflict(err) {
		return http.StatusConflict
	}
	return http.StatusBadGateway
}
