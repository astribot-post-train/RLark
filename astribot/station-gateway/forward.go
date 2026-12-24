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
// or one with no source address, is no way on.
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
	exists  bool
	rules   []string
	entries int      // how often hook enters it
	retired []string // the retired forwarder's rules in hook
}

func chainOf(listed []string, hook, chain string) tableChain {
	var found tableChain
	for _, line := range listed {
		switch {
		case line == "-N "+chain:
			found.exists = true
		case strings.HasPrefix(line, "-A "+chain+" "):
			found.rules = append(found.rules, line)
		case line == "-A "+hook+" -j "+chain:
			found.entries++
		case strings.HasPrefix(line, "-A "+hook+" ") && strings.Contains(line, retiredForwarder):
			found.retired = append(found.retired, line)
		}
	}
	return found
}

// tableScript is what iptables-restore --noflush is given to make one table's
// chain the stated rules, entered once from the top of hook; empty when the
// table, as listed, already is. With no rules the chain and its entry go.
// Rules of the retired forwarder go as the chain comes.
func tableScript(table, hook, chain string, rules, listed []string) string {
	has := chainOf(listed, hook, chain)
	asStated := has.exists && has.entries == 1 && slices.Equal(has.rules, rules) && len(has.retired) == 0
	dropEntry := "-D " + hook + " -j " + chain
	var script []string
	switch {
	case len(rules) == 0:
		script = slices.Repeat([]string{dropEntry}, has.entries)
		if has.exists {
			script = append(script, "-F "+chain, "-X "+chain)
		}
	case !asStated:
		// Declaring the chain empties it; the rules follow.
		script = append([]string{":" + chain + " - [0:0]"}, rules...)
		if has.entries == 0 {
			script = append(script, "-I "+hook+" 1 -j "+chain)
		} else {
			script = append(script, slices.Repeat([]string{dropEntry}, has.entries-1)...)
		}
		for _, rule := range has.retired {
			script = append(script, "-D"+strings.TrimPrefix(rule, "-A"))
		}
	}
	if len(script) == 0 {
		return ""
	}
	return "*" + table + "\n" + strings.Join(script, "\n") + "\nCOMMIT\n"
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
		if script := tableScript(t.table, t.hook, t.chain, t.rules, strings.Split(strings.TrimSpace(listed), "\n")); script != "" {
			if _, err := runIptables("iptables-restore", script, "-w", "5", "--noflush"); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}
