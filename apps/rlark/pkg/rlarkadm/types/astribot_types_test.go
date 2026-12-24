package types

import (
	"errors"
	"testing"
)

func TestParseDeployConfigRefusesContainerdSocket(t *testing.T) {
	_, err := ParseDeployConfig([]byte("plane: data\nkubernetes:\n  containerd-socket: /run/k3s/containerd/containerd.sock\n"))
	if !errors.Is(err, errContainerdSocket) {
		t.Fatalf("got %v", err)
	}
}
