package clock

import (
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodefile"
)

// timeDaemon is a time daemon this machine runs: the file of its own that
// gives it the server, and the command that has it read it.
type timeDaemon struct {
	path, content string
	reload        *exec.Cmd
}

// runningTimeDaemon is the time daemon that runs here, if one does. It is made
// to ask often: left to itself timesyncd takes its interval up to half an hour
// as soon as it is near, where its loop swings tens of milliseconds either way.
func runningTimeDaemon(server netip.Addr) (timeDaemon, bool) {
	active := func(unit string) bool { return exec.Command("systemctl", "is-active", "--quiet", unit).Run() == nil }
	switch {
	case active("chrony") || active("chronyd"):
		return timeDaemon{
			path:    "/etc/chrony/sources.d/rlark.sources",
			content: fmt.Sprintf("server %s iburst prefer trust minpoll 4 maxpoll 5\n", server),
			reload:  exec.Command("chronyc", "reload", "sources"),
		}, true
	case active("systemd-timesyncd"):
		return timeDaemon{
			path:    "/run/systemd/timesyncd.conf.d/rlark.conf",
			content: fmt.Sprintf("[Time]\nNTP=%s\nPollIntervalMinSec=16\nPollIntervalMaxSec=32\n", server),
			reload:  exec.Command("systemctl", "restart", "systemd-timesyncd"),
		}, true
	}
	return timeDaemon{}, false
}

// follow lays the daemon's file and reloads the daemon when that changed it.
func (d timeDaemon) follow() error {
	if err := os.MkdirAll(filepath.Dir(d.path), 0755); err != nil {
		return err
	}
	written, err := nodefile.Store(d.path, []byte(d.content), 0644)
	if err != nil || !written {
		return err
	}
	if output, err := d.reload.CombinedOutput(); err != nil {
		_ = os.Remove(d.path) // written but not read: the next pass tries again
		return fmt.Errorf("%s: %v: %s", d.reload, err, strings.TrimSpace(string(output)))
	}
	return nil
}
