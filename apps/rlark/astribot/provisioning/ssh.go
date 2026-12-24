package provisioning

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodessh"
	"github.com/rlinf/rlark/astribot/station/sshlogin"
	"golang.org/x/crypto/ssh"
)

// provisionSSH is a login to a new cluster's first machine with the account an administrator gave: scripts run as
// root with sudo, which reads the password on its standard input first.
type provisionSSH struct {
	client       *ssh.Client
	user         string
	sudoPassword []byte
}

// Login is a machine as it is logged in to. HostKey (a SHA256 fingerprint) and HostKeyAlgorithm are what the machine must
// show, where they are known; SudoPassword is what its sudo asks for.
type Login struct {
	Machine                   rlarkv1alpha1.ClusterProvisionMachine
	HostKey, HostKeyAlgorithm string
	Password, SudoPassword    []byte
}

// as is the login's machine, logged in to as user.
func (l Login) as(user string) nodessh.Host {
	return nodessh.Host{
		Address: l.Machine.Address, Port: int(l.Machine.Port), User: user, HostKey: l.HostKey, HostKeyAlgorithm: l.HostKeyAlgorithm,
	}
}

// DialMachine logs in with the password and checks the account may use sudo; it answers the host key shown.
func DialMachine(ctx context.Context, login Login) (Machine, string, error) {
	user := login.Machine.User
	client, shown, err := nodessh.DialPinned(ctx, login.as(user), login.Password)
	return withSudo(ctx, client, shown, err, user, login.SudoPassword)
}

// DialMachineRelay reaches the same pinned host through an authorized relay.
func DialMachineRelay(ctx context.Context, login Login, relay nodessh.Relay) (Machine, string, error) {
	user := login.Machine.User
	client, shown, err := nodessh.DialRelay(ctx, relay, login.as(user), login.Password)
	return withSudo(ctx, client, shown, err, user, login.SudoPassword)
}

// DialMachineKey logs in as root with RLark's login key, which a password login put on the machine
// (AuthorizeLoginKey), to the host that must show the recorded key: a retry needs no password.
func DialMachineKey(ctx context.Context, login Login, key ssh.Signer) (Machine, error) {
	client, shown, err := nodessh.DialKey(ctx, login.as("root"), key)
	connected, _, sudoErr := withSudo(ctx, client, shown, err, "root", nil)
	return connected, sudoErr
}

// AuthorizeLoginKey lets RLark's login key log in to the machine as root (sshd lets root in with a key by default).
func AuthorizeLoginKey(ctx context.Context, machine Machine, key ssh.Signer) error {
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key.PublicKey()))) + " rlark-login"
	_, err := machine.Run(ctx, sshlogin.Assign("line", line)+loginKeyFunctions+"authorize_login_key\n", nil, nil)
	return err
}

// ForgetLoginKey takes RLark's login key off a machine that is put back, by the name AuthorizeLoginKey gave it.
func ForgetLoginKey(ctx context.Context, machine Machine) error {
	if _, err := machine.Run(ctx, loginKeyFunctions+"forget_login_key\n", nil, nil); err != nil {
		return fmt.Errorf("take RLark's login key off the machine: %w", err)
	}
	return nil
}

// withSudo finishes a login: the account must be able to use sudo with sudoPassword.
func withSudo(
	ctx context.Context, client *ssh.Client, shown string, dialErr *nodessh.Error, user string, sudoPassword []byte,
) (Machine, string, error) {
	if dialErr != nil {
		return nil, "", dialErr
	}
	if err := nodessh.CheckSudo(ctx, client, user, sudoPassword); err != nil {
		_ = client.Close()
		return nil, "", err
	}
	return &provisionSSH{client: client, user: user, sudoPassword: sudoPassword}, shown, nil
}

// commandLimit ends a command that hangs on the machine, so that its stage fails and can be retried: well above the
// longest install over a slow link.
const commandLimit = 3 * time.Hour

func (m *provisionSSH) Run(ctx context.Context, script string, stdin io.Reader, line func(string)) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, commandLimit)
	defer cancel()
	input := nodessh.SudoInput(m.sudoPassword)
	defer clear(input)
	var out strings.Builder
	command := nodessh.Sudo(m.user) + "sh -c " + sshlogin.Quote(script) + " 2>&1"
	err := nodessh.Follow(ctx, m.client, command, nodessh.SudoStdin(m.user, input, stdin), func(text string) {
		out.WriteString(text + "\n")
		if line != nil {
			line(text)
		}
	})
	if err != nil {
		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		return out.String(), fmt.Errorf("%v: %s", err, strings.Join(lines[max(0, len(lines)-5):], " | "))
	}
	return out.String(), nil
}

func (m *provisionSSH) Close() error { return m.client.Close() }
