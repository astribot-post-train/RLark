package nodessh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// machineRunning logs in to a machine whose one command is run.
func machineRunning(t *testing.T, run func(ssh.Channel)) *ssh.Client {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		config := &ssh.ServerConfig{NoClientAuth: true}
		config.AddHostKey(signer)
		_, channels, requests, err := ssh.NewServerConn(conn, config)
		if err != nil {
			return
		}
		go ssh.DiscardRequests(requests)
		channel, commands, err := (<-channels).Accept()
		if err != nil {
			return
		}
		(<-commands).Reply(true, nil)
		run(channel)
	}()
	address := listener.Addr().(*net.TCPAddr)
	client, _, failure := DialPinned(context.Background(), Target{Address: "127.0.0.1", Port: address.Port, User: "ops"}, nil)
	if failure != nil {
		t.Fatal(failure)
	}
	t.Cleanup(func() { client.Close() })
	return client
}

func TestACommandThatHangsEndsWithItsContext(t *testing.T) {
	for name, call := range map[string]func(context.Context, *ssh.Client) error{
		"sudo": func(ctx context.Context, client *ssh.Client) error {
			if err := CheckSudo(ctx, client, "ops", []byte("secret")); err == nil || err.Reason != SSHFailure {
				return err
			}
			return context.DeadlineExceeded
		},
		"follow": func(ctx context.Context, client *ssh.Client) error {
			return Follow(ctx, client, "sleep infinity", nil, func(string) {})
		},
	} {
		t.Run(name, func(t *testing.T) {
			client := machineRunning(t, func(ssh.Channel) {})
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			ended := make(chan error, 1)
			go func() { ended <- call(ctx, client) }()
			select {
			case err := <-ended:
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("ended with %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("still waiting for the command")
			}
		})
	}
}

func TestFollowReadsLongLines(t *testing.T) {
	client := machineRunning(t, func(channel ssh.Channel) {
		channel.Write([]byte(strings.Repeat("=", 200<<10) + "\nend\n"))
		channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
		channel.Close()
	})
	var last string
	if err := Follow(context.Background(), client, "install", nil, func(line string) { last = line }); err != nil || last != "end" {
		t.Fatalf("last line %q, %v", last, err)
	}
}
