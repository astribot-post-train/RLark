// Package names keeps the names and name servers of the configuration in the node's files.
package names

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodefile"
)

// marker ends every line of the node's hosts file that this program
// owns. Nothing else writes lines with it.
const marker = " # rlark names"

// WriteHosts makes the marked lines of the hosts file the given names and
// leaves every other line alone. The file is written in place (over from its
// start, then cut), so a file bind-mounted at the path is followed and no
// failure in between leaves it empty.
func WriteHosts(path string, names []tunneldoc.HostName) error {
	current, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lines := slices.DeleteFunc(strings.Split(strings.TrimRight(string(current), "\n"), "\n"),
		func(line string) bool { return strings.HasSuffix(line, marker) })
	for _, name := range names {
		lines = append(lines, fmt.Sprintf("%s %s%s", name.Address, name.Name, marker))
	}
	wanted := strings.Join(lines, "\n") + "\n"
	if wanted == string(current) {
		return nil
	}
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err := file.WriteAt([]byte(wanted), 0); err != nil {
		return err
	}
	return file.Truncate(int64(len(wanted)))
}

// WriteResolv keeps the resolv.conf the node's kubelet gives to pods: the
// site's name servers where its network declares them, else what the machine
// itself uses, the first of its files that exists. Declaring name servers,
// or taking the declaration back, so reaches a node without anyone going to it.
func WriteResolv(path string, servers []string, machine []string) error {
	wanted := ""
	for _, server := range servers {
		wanted += "nameserver " + server + "\n"
	}
	if len(servers) == 0 {
		for _, file := range machine {
			if own, err := os.ReadFile(file); err == nil {
				wanted = string(own)
				break
			}
		}
	}
	// A node the installer did not make has no directory for it yet.
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	_, err := nodefile.Store(path, []byte(wanted), 0644)
	return err
}
