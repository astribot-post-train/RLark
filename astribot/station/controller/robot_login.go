package controller

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"golang.org/x/crypto/ssh"
	"k8s.io/apimachinery/pkg/types"
)

// entryHeadStart is how long the login through the entry device is waited for before the tunnel is tried beside it: an
// entry device that answers does so well within it, and one that left its address takes the relay's whole timeout to say so.
const entryHeadStart = 1500 * time.Millisecond

// robotLogin is a login to a robot's computer, and how its entry device is reached beside it. It has passwords of its
// own (accounts): another login may still be under way when the stage that uses this one ends and clears its own.
type robotLogin struct {
	node     *ssh.Client
	sudo     []byte
	entry    NodeSSHConfig
	accounts classAccounts
	err      error
}

func (l robotLogin) close() {
	if l.err == nil {
		l.node.Close()
	}
	l.accounts.clear()
}

// dialRobot logs in to a robot's computer for a change of hands, and says how its entry device is reached. A robot
// whose entry device no longer answers on the site's network (it took another address there) is reached through its
// tunnel, which it keeps in either hands, and the entry device through the computer, whose default route it is.
func (d *InstallerJoinDriver) dialRobot(ctx context.Context, op *stationv1alpha1.NodeOperation, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress) (robotLogin, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // the login that is still under way sends no password any more
	logins, pending := make(chan robotLogin, 2), 2
	go func(login robotLogin) {
		login.entry = entryConfig(class, login.accounts, at)
		login.node, login.sudo, _, login.err = dialNode(ctx, class, login.accounts, at)
		logins <- login
	}(robotLogin{accounts: accounts.clone()})
	var failed error
	select {
	case login := <-logins:
		if login.err == nil {
			return login, nil
		}
		login.close()
		// A site's hub that does not answer says nothing of the robot, whose tunnel may.
		if !errors.Is(login.err, ErrSSHJumpUnreachable) && !errors.Is(login.err, ErrSSHRelayUnreachable) {
			return robotLogin{}, login.err
		}
		failed, pending = login.err, 1
	case <-time.After(entryHeadStart):
	}
	go func(login robotLogin) {
		login.entry = entryConfig(class, login.accounts, at)
		login.node, login.sudo, login.err = d.dialNodeTunnel(ctx, op, class, login.accounts, at, &login.entry)
		logins <- login
	}(robotLogin{accounts: accounts.clone()})
	for ; pending > 0; pending-- {
		login := <-logins
		if login.err == nil {
			if pending == 2 {
				go func() { (<-logins).close() }()
			}
			return login, nil
		}
		login.close()
		// The entry device's own refusal says more than a dead route.
		if failed == nil || !errors.Is(login.err, ErrSSHJumpUnreachable) {
			failed = login.err
		}
	}
	return robotLogin{}, failed
}

// dialNodeTunnel logs in to the computer at its tunnel address and points entry at the entry device behind it.
func (d *InstallerJoinDriver) dialNodeTunnel(ctx context.Context, op *stationv1alpha1.NodeOperation, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress, entry *NodeSSHConfig) (*ssh.Client, []byte, error) {
	admission := &stationv1alpha1.NodeAdmission{}
	if err := d.Reader.Get(ctx, types.NamespacedName{Namespace: op.Namespace, Name: op.Spec.Admission}, admission); err != nil {
		return nil, nil, fmt.Errorf("read NodeAdmission %s: %w", op.Spec.Admission, err)
	}
	if admission.Status.Address == "" {
		return nil, nil, fmt.Errorf("%w: and the robot has no tunnel address", ErrSSHJumpUnreachable)
	}
	host := class.Spec.Access.Node
	tunnel := NodeSSHConfig{Address: net.JoinHostPort(admission.Status.Address, strconv.Itoa(int(host.Port))), User: host.User,
		HostKeyFingerprint: at.NodeHostKey, Password: accounts.node, HostKeyAlgorithms: classHostKeyAlgorithms}
	node, err := DialNodeSSH(ctx, tunnel)
	if err != nil {
		// Neither way in answers: the robot is not there (off, unplugged), which a return can go on without.
		var mismatch *SSHHostKeyMismatchError
		if !errors.Is(err, ErrSSHCredentialRejected) && !errors.As(err, &mismatch) {
			err = fmt.Errorf("%w: %v", ErrSSHJumpUnreachable, err)
		}
		return nil, nil, fmt.Errorf("the entry device does not answer and neither does the tunnel: %w", err)
	}
	route, err := RunNodeSSHStream(ctx, node, "ip -4 route show default", nil)
	fields := strings.Fields(string(route))
	if err != nil || len(fields) < 3 || fields[1] != "via" {
		node.Close()
		return nil, nil, fmt.Errorf("read the computer's default route to its entry device: %q %v", route, err)
	}
	entry.Address, entry.Via, entry.Jump = net.JoinHostPort(fields[2], strconv.Itoa(int(class.Spec.Access.Entry.Port))), "", &tunnel
	return node, sudoPassword(ctx, node, accounts.sudo), nil
}
