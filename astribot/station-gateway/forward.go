package main

import (
	"errors"
	"fmt"
	"net/netip"
	"os/exec"
	"slices"
	"strings"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
)

// The chains this program owns, one in each table, each entered from the top
// of its hook; nothing else of the tables is touched.
const (
	forwardChain = "RLARK-STATION-FORWARD"
	snatChain    = "RLARK-STATION-SNAT"
)

// retiredForwarder tags the rules station-forwarder left in FORWARD and
// POSTROUTING: it never removed its rules. A gateway that forwards itself
// removes them; once every site has had such a gateway this goes.
const retiredForwarder = "--comment rlark-station-forwarder-v1"

// forward is a network beyond this node it carries the traffic of sources to.
type forward struct {
	destination netip.Prefix
	sources     []netip.Addr
}

func parseForwards(declared []tunneldoc.Forward) ([]forward, error) {
	var forwards []forward
	for _, d := range declared {
		destination, err := netip.ParsePrefix(d.Destination)
		if err != nil || !destination.Addr().Is4() || destination.Bits() == 0 || len(d.Sources) == 0 {
			return nil, errors.New("a forward requires a non-default IPv4 destination prefix and sources")
		}
		f := forward{destination: destination}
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
	route, link, err := wayTo(destination.Addr().AsSlice())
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
func (f forward) rules(way egress, tunnel string) (filter, nat []string) {
	destination := f.destination.Masked()
	for _, source := range f.sources {
		filter = append(filter, fmt.Sprintf("-A %s -s %s/32 -d %s -i %s -o %s -j ACCEPT",
			forwardChain, source, destination, tunnel, way.link))
		nat = append(nat, fmt.Sprintf("-A %s -s %s/32 -d %s -o %s -j SNAT --to-source %s",
			snatChain, source, destination, way.link, way.source))
	}
	filter = append(filter, fmt.Sprintf("-A %s -s %s -i %s -o %s -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT",
		forwardChain, destination, way.link, tunnel))
	return filter, nat
}

// tableChain is what a table, as `iptables -S` lists it, has of one chain.
type tableChain struct {
	hook, name string
	exists     bool
	rules      []string
	entries    int // how often hook enters it
}

func chainOf(listed []string, hook, name string) tableChain {
	found := tableChain{hook: hook, name: name}
	for _, line := range listed {
		switch {
		case line == "-N "+name:
			found.exists = true
		case strings.HasPrefix(line, "-A "+name+" "):
			found.rules = append(found.rules, line)
		case line == "-A "+hook+" -j "+name:
			found.entries++
		}
	}
	return found
}

func (c tableChain) states(rules []string) bool {
	return c.exists && c.entries == 1 && slices.Equal(c.rules, rules)
}

// dropEntries are the commands that take count of the entries out of the hook.
func (c tableChain) dropEntries(count int) []string {
	return slices.Repeat([]string{"-D " + c.hook + " -j " + c.name}, count)
}

// removal are the commands that take the chain and its entries away.
func (c tableChain) removal() []string {
	commands := c.dropEntries(c.entries)
	if c.exists {
		commands = append(commands, "-F "+c.name, "-X "+c.name)
	}
	return commands
}

// restatement are the commands that make the chain the rules, entered once.
func (c tableChain) restatement(rules []string) []string {
	// Declaring the chain empties it; the rules follow.
	commands := append([]string{":" + c.name + " - [0:0]"}, rules...)
	if c.entries == 0 {
		return append(commands, "-I "+c.hook+" 1 -j "+c.name)
	}
	return append(commands, c.dropEntries(c.entries-1)...)
}

// retiredRemoval are the commands that take the retired forwarder's rules out of hook.
func retiredRemoval(listed []string, hook string) []string {
	var commands []string
	for _, line := range listed {
		if rule, ok := strings.CutPrefix(line, "-A "+hook+" "); ok && strings.Contains(rule, retiredForwarder) {
			commands = append(commands, "-D "+hook+" "+rule)
		}
	}
	return commands
}

// tableScript is what iptables-restore --noflush is given to make one table's
// chain the stated rules, entered once from the top of hook; empty when the
// table, as listed, already is. With no rules the chain and its entry go.
// Rules of the retired forwarder go as the chain comes.
func tableScript(table, hook, chain string, rules, listed []string) string {
	has, retired := chainOf(listed, hook, chain), retiredRemoval(listed, hook)
	var commands []string
	switch {
	case len(rules) == 0:
		commands = has.removal()
	case !has.states(rules) || len(retired) > 0:
		commands = append(has.restatement(rules), retired...)
	}
	if len(commands) == 0 {
		return ""
	}
	return "*" + table + "\n" + strings.Join(commands, "\n") + "\nCOMMIT\n"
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

// applyForwards keeps the node's two chains what forwards states: rules for
// these sources only, the packets leaving from the node's address on the way
// to each network. A node that forwards nothing has neither chain.
func applyForwards(forwards []forward, tunnel string) error {
	var filter, nat []string
	for _, f := range forwards {
		way, err := egressOf(f.destination, tunnel)
		if err != nil {
			return err
		}
		accept, translate := f.rules(way, tunnel)
		filter, nat = append(filter, accept...), append(nat, translate...)
	}
	var errs []error
	for _, t := range []struct {
		table, hook, chain string
		rules              []string
	}{
		{"filter", "FORWARD", forwardChain, filter},
		{"nat", "POSTROUTING", snatChain, nat},
	} {
		listed, err := runIptables("iptables", "", "-w", "5", "-t", t.table, "-S")
		if err != nil {
			errs = append(errs, err)
			continue
		}
		lines := strings.Split(strings.TrimSpace(listed), "\n")
		if script := tableScript(t.table, t.hook, t.chain, t.rules, lines); script != "" {
			if _, err := runIptables("iptables-restore", script, "-w", "5", "--noflush"); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}
