// Package forward carries the tunnel's traffic on to the networks beyond this
// node that the document declares, with iptables.
package forward

import (
	"errors"
	"fmt"
	"net/netip"
	"os/exec"
	"slices"
	"strings"

	"github.com/rlinf/rlark/astribot/station-gateway/routes"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
)

// tableChain is a chain this program owns, entered from the top of its table's
// hook; nothing else of the tables is touched.
type tableChain struct{ table, hook, name string }

var (
	forwardChain = tableChain{"filter", "FORWARD", "RLARK-STATION-FORWARD"}
	snatChain    = tableChain{"nat", "POSTROUTING", "RLARK-STATION-SNAT"}
)

// Forward is a network beyond this node it carries the traffic of sources to.
type Forward struct {
	destination netip.Prefix
	sources     []netip.Addr
}

func Parse(declared []tunneldoc.Forward) ([]Forward, error) {
	var forwards []Forward
	for _, d := range declared {
		destination, err := netip.ParsePrefix(d.Destination)
		if err != nil || !destination.Addr().Is4() || destination.Bits() == 0 || len(d.Sources) == 0 {
			return nil, errors.New("a forward requires a non-default IPv4 destination prefix and sources")
		}
		f := Forward{destination: destination}
		for _, text := range d.Sources {
			source, err := netip.ParseAddr(text)
			if err != nil || !source.Is4() {
				return nil, errors.New("a forward's sources are IPv4 addresses")
			}
			f.sources = append(f.sources, source)
		}
		forwards = append(forwards, f)
	}
	return forwards, nil
}

// egress is where the node sends what it forwards to destination: the
// interface and source address of its own route there.
type egress struct {
	link   string
	source netip.Addr
}

// egressOf is the node's route to destination. A route back into the tunnel,
// or one with no source address, cannot carry it on.
func egressOf(destination netip.Prefix, tunnel string) (egress, error) {
	route, link, err := routes.WayTo(destination.Addr().AsSlice())
	if err != nil {
		return egress{}, fmt.Errorf("forwarded network %s: %w", destination, err)
	}
	source, ok := netip.AddrFromSlice(route.Src.To4())
	if link.Attrs().Name == tunnel || !ok {
		return egress{}, fmt.Errorf("forwarded network %s is routed through %s from %v, not through a network of this node",
			destination, link.Attrs().Name, route.Src)
	}
	return egress{link: link.Attrs().Name, source: source}, nil
}

// rules are the forward's in the two chains, as `iptables -S` lists them.
func (f Forward) rules(way egress, tunnel string) (filter, nat []string) {
	destination := f.destination.Masked()
	for _, source := range f.sources {
		filter = append(filter, fmt.Sprintf("-A %s -s %s/32 -d %s -i %s -o %s -j ACCEPT",
			forwardChain.name, source, destination, tunnel, way.link))
		nat = append(nat, fmt.Sprintf("-A %s -s %s/32 -d %s -o %s -j SNAT --to-source %s",
			snatChain.name, source, destination, way.link, way.source))
	}
	filter = append(filter, fmt.Sprintf("-A %s -s %s -i %s -o %s -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT",
		forwardChain.name, destination, way.link, tunnel))
	return filter, nat
}

// state is what the table, as `iptables -S` listed it, has of the chain: whether
// it is there, how often the hook enters it, and its rules.
func (c tableChain) state(listed []string) (exists bool, entries int, rules []string) {
	for _, line := range listed {
		switch {
		case line == "-N "+c.name:
			exists = true
		case line == "-A "+c.hook+" -j "+c.name:
			entries++
		case strings.HasPrefix(line, "-A "+c.name+" "):
			rules = append(rules, line)
		}
	}
	return exists, entries, rules
}

// script is what iptables-restore --noflush is given to make the chain the
// rules, entered once; empty when the table, as `iptables -S` listed it,
// already has it so. With no rules the chain and its entry go.
func (c tableChain) script(rules, listed []string) string {
	exists, entries, stated := c.state(listed)
	leave := "-D " + c.hook + " -j " + c.name
	var commands []string
	switch {
	case len(rules) == 0:
		commands = slices.Repeat([]string{leave}, entries)
		if exists {
			commands = append(commands, "-F "+c.name, "-X "+c.name)
		}
	case !exists || entries != 1 || !slices.Equal(stated, rules):
		// Declaring the chain empties it; the rules follow.
		commands = append([]string{":" + c.name + " - [0:0]"}, rules...)
		if entries == 0 {
			commands = append(commands, "-I "+c.hook+" 1 -j "+c.name)
		} else {
			commands = append(commands, slices.Repeat([]string{leave}, entries-1)...)
		}
	}
	if len(commands) == 0 {
		return ""
	}
	return "*" + c.table + "\n" + strings.Join(commands, "\n") + "\nCOMMIT\n"
}

// keep makes the chain the rules in the kernel.
func (c tableChain) keep(rules []string) error {
	listed, err := runIptables("iptables", "", "-w", "5", "-t", c.table, "-S")
	if err != nil {
		return err
	}
	if script := c.script(rules, strings.Split(strings.TrimSpace(listed), "\n")); script != "" {
		_, err = runIptables("iptables-restore", script, "-w", "5", "--noflush")
	}
	return err
}

// runIptables runs iptables or iptables-restore and returns what it printed;
// what it says on stderr (a backend's warnings) is only for its errors.
func runIptables(program, stdin string, args ...string) (string, error) {
	command := exec.Command(program, args...)
	command.Stdin = strings.NewReader(stdin)
	var stdout, stderr strings.Builder
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		return "", fmt.Errorf("%s %s: %w: %s", command.Path, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// Apply keeps the node's two chains what forwards states: rules for
// these sources only, the packets leaving from the node's address on the way
// to each network. A node that forwards nothing has neither chain.
func Apply(forwards []Forward, tunnel string) error {
	var filter, nat []string
	for _, f := range forwards {
		way, err := egressOf(f.destination, tunnel)
		if err != nil {
			return err
		}
		accept, translate := f.rules(way, tunnel)
		filter, nat = append(filter, accept...), append(nat, translate...)
	}
	return errors.Join(forwardChain.keep(filter), snatChain.keep(nat))
}
