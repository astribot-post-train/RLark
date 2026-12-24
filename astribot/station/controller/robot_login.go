package controller

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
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

// onRobot is onMachine for a stage of a change of hands, which is logged in to the robot throughout.
func onRobot(run func(machineStage, context.Context, robotLogin) (done bool, nodeUID string, err error)) stageRun {
	return onMachine(func(s machineStage, ctx context.Context) (done bool, nodeUID string, err error) {
		robot, err := s.dialRobot(ctx)
		if err != nil {
			return false, "", err
		}
		defer robot.close()
		return run(s, ctx, robot)
	})
}

// dialRobot logs in to a robot's computer for a change of hands, and says how its entry device is reached. A robot
// whose entry device no longer answers on the site's network (it took another address there) is reached through its
// tunnel, which it keeps in either hands, and the entry device through the computer, whose default route it is.
func (s machineStage) dialRobot(ctx context.Context) (robotLogin, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // the login that is still under way sends no password any more
	logins := make(chan robotLogin, 2)
	pending := 1
	s.beginLogin(ctx, logins, dialThroughEntry)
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
		failed, pending = login.err, 0
	case <-time.After(entryHeadStart):
	}
	s.beginLogin(ctx, logins, s.dialThroughTunnel)
	return firstLogin(logins, pending+1, failed)
}

// beginLogin dials on its own, with accounts of its own, and sends what came of it to logins.
func (s machineStage) beginLogin(ctx context.Context, logins chan<- robotLogin, dial func(context.Context, classMachine) robotLogin) {
	robot := s.classMachine
	robot.accounts = robot.accounts.clone()
	go func() {
		login := dial(ctx, robot)
		login.accounts = robot.accounts
		logins <- login
	}()
}

// firstLogin is the first of the pending logins that gets in; those after it are closed as they end. When none does,
// the error is the one that says most of the robot; failed is that of a login that ended before.
func firstLogin(logins <-chan robotLogin, pending int, failed error) (robotLogin, error) {
	for ; pending > 0; pending-- {
		login := <-logins
		if login.err == nil {
			go closeLogins(logins, pending-1)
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

func closeLogins(logins <-chan robotLogin, pending int) {
	for range pending {
		(<-logins).close()
	}
}

// dialThroughEntry logs in to the computer behind the entry device.
func dialThroughEntry(ctx context.Context, robot classMachine) robotLogin {
	node, sudo, _, err := robot.dialNode(ctx)
	return robotLogin{node: node, sudo: sudo, entry: robot.entryConfig(), err: err}
}

// dialThroughTunnel logs in to the computer at its tunnel address, behind which the entry device is reached.
func (s machineStage) dialThroughTunnel(ctx context.Context, robot classMachine) robotLogin {
	admission, err := s.admission(ctx)
	if err != nil {
		return robotLogin{err: err}
	}
	if admission.Status.Address == "" {
		return robotLogin{err: fmt.Errorf("%w: and the robot has no tunnel address", ErrSSHJumpUnreachable)}
	}
	tunnel := robot.nodeConfig(admission.Status.Address)
	node, err := DialNodeSSH(ctx, tunnel)
	if err != nil {
		// Neither way in answers: the robot is not there (off, unplugged), which a return can go on without.
		if !refusedLogin(err) {
			err = fmt.Errorf("%w: %v", ErrSSHJumpUnreachable, err)
		}
		return robotLogin{err: fmt.Errorf("the entry device does not answer and neither does the tunnel: %w", err)}
	}
	route, err := RunNodeSSHStream(ctx, node, "ip -4 route show default", nil)
	fields := strings.Fields(string(route))
	if err != nil || len(fields) < 3 || fields[1] != "via" {
		node.Close()
		return robotLogin{err: fmt.Errorf("read the computer's default route to its entry device: %q %v", route, err)}
	}
	entry := robot.entryConfig()
	entry.Address, entry.Via, entry.Jump = hostPort(fields[2], robot.class.Spec.Access.Entry.Port), "", &tunnel
	return robotLogin{node: node, sudo: sudoPassword(ctx, node, robot.accounts.sudo), entry: entry}
}
