package main

import (
	"strings"
	"testing"
)

// The scripts ask a document for the machine's own address and for where the site network has a name: none for a name
// that is at this machine, one it does not have, and a machine without a document.
func TestTheScriptsReadTheTunnelDocument(t *testing.T) {
	const document = `{"peers":[{"publicKey":"k","allowedIPs":["198.18.99.1/32"]}], "names": [
  {"address": "198.18.99.1", "name": "cp.test"}, {"name": "cp.here", "address": "198.18.99.8"}],
  "interface": "st-hub0", "address": "198.18.99.8/32"}`
	for script, want := range map[string]string{
		"tunnel_address":                                                 "198.18.99.8",
		"named_elsewhere cp.test 198.18.99.8":                            "198.18.99.1",
		"named_elsewhere cp.here 198.18.99.8":                            "",
		"named_elsewhere cp.none 198.18.99.8":                            "",
		"rm $DOCUMENT; named_elsewhere cp.test 198.18.99.8 2>/dev/null":  "",
		`"$B/station-bootstrap" document-interface "$(tunnel_document)"`: "st-hub0",
	} {
		h := newHost(t)
		h.write("var/lib/station/wg/last-applied.json", document)
		output, err := h.run("set -eu; . ./lib.sh; . ./lib-tunnel.sh; TUNNEL_INTERFACE=st-hub0; printf %s \"$("+script+")\"",
			"DOCUMENT="+h.path("var/lib/station/wg/last-applied.json"))
		if err != nil || output != want {
			t.Errorf("%s: %q %v, want %q", script, output, err, want)
		}
	}
}

// A document that cannot be read does not say that the control plane is nowhere else.
func TestAnUnreadableTunnelDocumentIsAFailure(t *testing.T) {
	h := newHost(t)
	h.write("var/lib/station/wg/last-applied.json", "{")
	output, err := h.run("set -eu; . ./lib.sh; . ./lib-tunnel.sh; elsewhere=$(named_elsewhere cp.test 198.18.99.8); echo goes on")
	if err == nil || !strings.Contains(output, "FAILED: read the tunnel document") {
		t.Fatalf("%v\n%s", err, output)
	}
}
