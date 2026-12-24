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
		if got := runsMode(&corev1.Container{Command: test.command, Args: test.args}, "cluster"); got != test.want {
			t.Errorf("%q %q runs the cluster mode: %v", test.command, test.args, got)
		}
	}
}

func TestAnArgumentKeepsItsForm(t *testing.T) {
	for _, test := range []struct{ args, want []string }{
		{[]string{"--image=old", "--other"}, []string{"--image=new", "--other"}},
		{[]string{"--image", "old", "--other"}, []string{"--image", "new", "--other"}},
	} {
		argument, found := FindArgument(test.args, "--image")
		if !found || argument.Repeated || argument.Value != "old" {
			t.Fatalf("%q: %+v, %v", test.args, argument, found)
		}
		if argument.Set(test.args, "new"); !slices.Equal(test.args, test.want) {
			t.Errorf("got %q, want %q", test.args, test.want)
		}
	}
	if argument, _ := FindArgument([]string{"--image=first", "--image", "second"}, "--image"); !argument.Repeated || argument.Value != "first" {
		t.Errorf("repeated argument: %+v", argument)
	}
}
