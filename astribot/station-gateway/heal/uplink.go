package heal

import (
	"bytes"
	"fmt"
	"log"
	"net"
	"os/exec"

	"github.com/rlinf/rlark/astribot/station-gateway/holder"
	"github.com/rlinf/rlark/astribot/station-gateway/routes"
	"github.com/vishvananda/netlink"
)

// wholeUplink names the uplink the hub has a route through when that has an
// IPv4 address, "" otherwise.
func wholeUplink(hub net.IP) string {
	_, uplink, err := routes.WayTo(hub)
	if err != nil {
		return ""
	}
	if addresses, err := netlink.AddrList(uplink, netlink.FAMILY_V4); err != nil || len(addresses) == 0 {
		return ""
	}
	return uplink.Attrs().Name
}

// uplinkKept says why the uplink is to be kept as it is, "" when it is not.
func uplinkKept(whole string, hub net.IP) string {
	if whole != "" {
		return fmt.Sprintf("%s has its address and a route to %s", whole, hub)
	}
	if holder.Vendor() {
		// Taking the uplink down and up moves the machine's own network (a
		// robot's x86 and its Orin talk over it): not under its vendor. A Run
		// that uses the machine is no reason: RLark's repairs wait for no Run.
		return "the vendor holds the machine"
	}
	return ""
}

// uplinkAgain takes the uplink up again through whatever manages it, so its
// address and routes come back as that manager has them: NetworkManager
// (robots, workstations), systemd-networkd, else the link itself down and up.
func uplinkAgain(name string) string {
	if name == "" {
		return "skipped: the uplink was never seen"
	}
	for _, command := range [][]string{{"nmcli", "device", "up", name}, {"networkctl", "reconfigure", name}} {
		if _, err := exec.LookPath(command[0]); err != nil {
			continue
		}
		output, err := exec.Command(command[0], command[1:]...).CombinedOutput()
		if err == nil {
			return fmt.Sprintf("%s: %s", command[0], bytes.TrimSpace(output))
		}
		log.Printf("link: %v: %v: %s", command, err, bytes.TrimSpace(output))
	}
	l, err := netlink.LinkByName(name)
	if err == nil {
		err = netlink.LinkSetDown(l)
	}
	if err == nil {
		err = netlink.LinkSetUp(l)
	}
	if err != nil {
		return fmt.Sprintf("%s down and up: %v", name, err)
	}
	return name + " down and up"
}
