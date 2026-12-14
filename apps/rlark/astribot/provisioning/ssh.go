package provisioning

import (
	"context"
	"fmt"
	"io"
	"strings"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodessh"
	"golang.org/x/crypto/ssh"
)

// provisionSSH is a login to a new cluster's first machine with the account an administrator gave: scripts run as
// root with sudo, which reads the password on its standard input first.
type provisionSSH struct {
	client       *ssh.Client
	user         string
	sudoPassword []byte
}

// DialMachine logs in and checks the account may use sudo.
func DialMachine(ctx context.Context, machine rlarkv1alpha1.ClusterProvisionMachine, password []byte, hostKey string) (Machine, string, error) {
	client, shown, err := nodessh.DialPinned(ctx, machine.Address, int(machine.Port), machine.User, hostKey, "", password)
	return withSudo(client, shown, err, machine.User, password)
}

// DialMachinePinned logs in to a host that must show the pinned key.
func DialMachinePinned(ctx context.Context, machine rlarkv1alpha1.ClusterProvisionMachine, password, sudoPassword []byte, hostKey, hostKeyAlgorithm string) (Machine, string, error) {
	client, shown, err := nodessh.DialPinned(ctx, machine.Address, int(machine.Port), machine.User, hostKey, hostKeyAlgorithm, password)
	return withSudo(client, shown, err, machine.User, sudoPassword)
}

// DialMachineRelay reaches the same pinned host through an authorized relay.
func DialMachineRelay(ctx context.Context, machine rlarkv1alpha1.ClusterProvisionMachine, password, sudoPassword []byte, hostKey, hostKeyAlgorithm, relayEndpoint, relayToken string) (Machine, string, error) {
	client, shown, err := nodessh.DialRelay(ctx, relayEndpoint, machine.Address, int(machine.Port), machine.User, hostKey, hostKeyAlgorithm, relayToken, password)
	return withSudo(client, shown, err, machine.User, sudoPassword)
}

// withSudo finishes a login: the account must be able to use sudo with sudoPassword.
func withSudo(client *ssh.Client, shown string, dialErr *nodessh.Error, user string, sudoPassword []byte) (Machine, string, error) {
	if dialErr != nil {
		return nil, "", dialErr
	}
	if err := nodessh.CheckSudo(client, user, sudoPassword); err != nil {
		_ = client.Close()
		return nil, "", err
	}
	return &provisionSSH{client: client, user: user, sudoPassword: sudoPassword}, shown, nil
}

func (m *provisionSSH) Run(_ context.Context, script string, stdin io.Reader, line func(string)) (string, error) {
	input := nodessh.SudoInput(m.sudoPassword)
	defer clear(input)
	var out strings.Builder
	err := nodessh.Follow(m.client, nodessh.Sudo(m.user)+"sh -c "+nodessh.Quote(script)+" 2>&1", nodessh.SudoStdin(m.user, input, stdin), func(text string) {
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
