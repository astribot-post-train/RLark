package nodessh

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rlinf/rlark/astribot/station/sshlogin"
)

// What a command reads is the same whether or not sudo asks for the password.
func TestSudoStdinPastThePassword(t *testing.T) {
	for name, asks := range map[string]string{"asks": "IFS= read -r password\n", "asks for none": ""} {
		t.Run(name, func(t *testing.T) {
			bin := t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "sudo"), []byte("#!/bin/sh\n"+asks+"shift 3\nexec \"$@\"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			data := "first\n" + strings.Repeat("\x00\xff\n", 100000)
			command := exec.Command("sh", "-c", Sudo("ops")+"sh -c "+sshlogin.Quote("cat"))
			command.Env = []string{"PATH=" + bin + ":" + os.Getenv("PATH")}
			command.Stdin = SudoStdin("ops", SudoInput([]byte("secret")), strings.NewReader(data))
			out, err := command.Output()
			if err != nil || string(out) != data {
				t.Fatalf("the command read %d bytes, want %d (%v)", len(out), len(data), err)
			}
		})
	}
}
