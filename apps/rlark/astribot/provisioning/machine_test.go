package provisioning

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// localMachine runs the scripts here, with the programs of bin in front of the machine's own.
type localMachine struct{ bin string }

func (m localMachine) Run(ctx context.Context, script string, stdin io.Reader, _ func(string)) (string, error) {
	command := exec.CommandContext(ctx, "sh", "-c", script)
	command.Env = []string{"PATH=" + m.bin + ":" + os.Getenv("PATH")}
	command.Stdin = stdin
	out, err := command.CombinedOutput()
	return string(out), err
}

func (m localMachine) Close() error { return nil }

// nvidia-smi says on its standard output that the driver does not answer: that is no GPU model, and the readback says it.
func TestAFailingNvidiaSMIIsNoGPU(t *testing.T) {
	for _, tc := range []struct{ name, script, readback, gpu string }{
		{"driver answers", "echo 'NVIDIA H20'; echo 'NVIDIA H20'", "2 × NVIDIA H20; ", "NVIDIA H20"},
		{"driver fails", "echo 'NVIDIA-SMI has failed: no driver'; exit 9", "no NVIDIA GPU (nvidia-smi failed: NVIDIA-SMI has failed: no driver); ", ""},
		{"no GPU", "exit 0", "no NVIDIA GPU; ", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin := t.TempDir()
			for name, body := range map[string]string{"nvidia-smi": tc.script, "modprobe": "exit 0", "curl": "exit 0"} {
				if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			facts, readback, _ := ReadMachine(t.Context(), localMachine{bin}, 0)
			if !strings.Contains(readback, tc.readback) {
				t.Fatalf("readback %q", readback)
			}
			if (len(facts.GPUs) == 1) != (tc.gpu != "") || tc.gpu != "" && (facts.GPUs[0].Model != tc.gpu || facts.GPUs[0].Count != 2) {
				t.Fatalf("GPUs %v", facts.GPUs)
			}
		})
	}
}
