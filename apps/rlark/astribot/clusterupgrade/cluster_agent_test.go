package clusterupgrade

import (
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

func TestTheModeIsReadAsItIsGiven(t *testing.T) {
	for _, test := range []struct {
		command, args []string
		want          bool
	}{
		{args: []string{"--mode=cluster"}, want: true},
		{args: []string{"/agent", "--mode", "cluster"}, want: true},
		{command: []string{"/agent", "--mode"}, args: []string{"cluster"}, want: true},
		{args: []string{"--mode"}},
		{args: []string{"--mode", "node"}},
		{args: []string{"--mode=cluster", "--mode=node"}},
	} {
		if got := runsMode(corev1.Container{Command: test.command, Args: test.args}, "cluster"); got != test.want {
			t.Errorf("%q %q runs the cluster mode: %v", test.command, test.args, got)
		}
	}
}

func TestAnArgumentKeepsItsForm(t *testing.T) {
	for _, test := range []struct{ args, want []string }{
		{[]string{"--image=old", "--other"}, []string{"--image=new", "--other"}},
		{[]string{"--image", "old", "--other"}, []string{"--image", "new", "--other"}},
	} {
		if value := Argument(test.args, "--image"); value != "old" {
			t.Fatalf("%q: read %q", test.args, value)
		}
		if !SetArgument(test.args, "--image", "new") || !slices.Equal(test.args, test.want) {
			t.Errorf("got %q, want %q", test.args, test.want)
		}
	}
	repeated := []string{"--image=first", "--image", "second"}
	if value := Argument(repeated, "--image"); value != "" || SetArgument(repeated, "--image", "new") {
		t.Errorf("a repeated argument was read as %q or set: %q", value, repeated)
	}
}
