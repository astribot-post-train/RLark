package controller

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/rlinf/rlark/astribot/station/sshlogin"
)

var (
	//go:embed scripts/read-serial.sh
	readSerialScript string
	//go:embed scripts/read-body-serial.sh
	readBodySerialScript string
)

// bodySerialPattern is an SN that ends in the three digits that number a machine.
var bodySerialPattern = regexp.MustCompile(`^[A-Za-z0-9-]{0,61}[0-9]{3}$`)

// MachineInspection is what a login says a machine is.
type MachineInspection struct {
	// Serial is read on the entry device.
	Serial string
	// BodySerial is the SN of its body, empty where its class names none or
	// the file does not hold one.
	BodySerial string
	// NodeHostKey is the key the computer behind it showed; NodeName the
	// name it is a node under, empty if it is none.
	NodeHostKey, NodeName string
}

// MachineInspector logs in to a machine and reads what it is. The serial is
// returned even when the computer behind the entry device does not answer.
type MachineInspector interface {
	Inspect(ctx context.Context, class string, at MachineAddress) (MachineInspection, error)
}

// SSHMachineInspector inspects with the accounts of the machine's class.
type SSHMachineInspector struct{ Access NodeClassAccess }

func (i SSHMachineInspector) Inspect(ctx context.Context, name string, at MachineAddress) (MachineInspection, error) {
	machine, err := i.Access.machine(ctx, name, at)
	if err != nil {
		return MachineInspection{}, err
	}
	defer machine.accounts.clear()
	entry, _, err := machine.dialEntry(ctx)
	if err != nil {
		return MachineInspection{}, err
	}
	serial, err := runNodeScript(ctx, entry, sshlogin.Assign("FILE", machine.class.Spec.Access.Entry.SerialFile)+readSerialScript)
	_ = entry.Close()
	if err != nil {
		return MachineInspection{}, fmt.Errorf("read the machine's serial on its entry device: %w", err)
	}
	seen := MachineInspection{Serial: strings.TrimSpace(string(serial))}
	if seen.Serial == "" {
		return seen, errors.New("the entry device's serial file is empty")
	}
	node, sudo, hostKey, err := machine.dialNode(ctx)
	if err != nil {
		return seen, err
	}
	defer node.Close()
	output, err := RunNodeSudoScript(ctx, node, installObservationScript, sudo)
	if err != nil {
		return seen, fmt.Errorf("read whether the machine is a node: %w", err)
	}
	seen.NodeHostKey, seen.NodeName = hostKey, parseInstallObservation(output).Node
	if naming := machine.class.Spec.Naming; naming != nil && naming.BodySerial != nil {
		line, err := runNodeScript(ctx, node, sshlogin.Assign("KEY", naming.BodySerial.Key, "FILE", naming.BodySerial.File)+readBodySerialScript)
		if err != nil {
			return seen, fmt.Errorf("read the SN of the machine's body: %w", err)
		}
		if serial := strings.TrimSpace(string(line)); bodySerialPattern.MatchString(serial) {
			seen.BodySerial = serial
		}
	}
	return seen, nil
}
