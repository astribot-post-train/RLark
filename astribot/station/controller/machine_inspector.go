package controller

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/rlinf/rlark/astribot/station/sshlogin"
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
	class, accounts, err := i.Access.class(ctx, name)
	if err != nil {
		return MachineInspection{}, err
	}
	defer accounts.clear()
	entry, _, err := dialEntry(ctx, class, accounts, at)
	if err != nil {
		return MachineInspection{}, err
	}
	serial, err := RunNodeSSHStream(ctx, entry, "tr -d '\\000' < "+sshlogin.Quote(class.Spec.Access.Entry.SerialFile), nil)
	_ = entry.Close()
	if err != nil {
		return MachineInspection{}, fmt.Errorf("read the machine's serial on its entry device: %w", err)
	}
	seen := MachineInspection{Serial: strings.TrimSpace(string(serial))}
	if seen.Serial == "" {
		return seen, errors.New("the entry device's serial file is empty")
	}
	node, sudo, hostKey, err := dialNode(ctx, class, accounts, at)
	if err != nil {
		return seen, err
	}
	defer node.Close()
	output, err := RunNodeSudoScript(ctx, node, installObservationScript, sudo)
	if err != nil {
		return seen, fmt.Errorf("read whether the machine is a node: %w", err)
	}
	seen.NodeHostKey, seen.NodeName = hostKey, parseInstallObservation(output).Node
	if naming := class.Spec.Naming; naming != nil && naming.BodySerial != nil {
		line, err := RunNodeSSHStream(ctx, node, "sed -n "+sshlogin.Quote("s/^"+naming.BodySerial.Key+": *//p")+" "+sshlogin.Quote(naming.BodySerial.File)+" || true", nil)
		if err != nil {
			return seen, fmt.Errorf("read the SN of the machine's body: %w", err)
		}
		if serial := strings.TrimSpace(string(line)); bodySerialPattern.MatchString(serial) {
			seen.BodySerial = serial
		}
	}
	return seen, nil
}
