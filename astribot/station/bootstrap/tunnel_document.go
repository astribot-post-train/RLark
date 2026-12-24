package main

import (
	"encoding/json"
	"log"
	"os"
	"strings"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
)

// readDocument is the tunnel document in a file of the machine, which the
// scripts ask for its fields (lib-tunnel.sh).
func readDocument(path string) tunneldoc.NodeConfig {
	data, err := os.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	var document tunneldoc.NodeConfig
	if err := json.Unmarshal(data, &document); err != nil {
		log.Fatalf("%s: %v", path, err)
	}
	return document
}

// documentAddress is the machine's own address in the document, without its prefix length.
func documentAddress(path string) string {
	address, _, _ := strings.Cut(readDocument(path).Address, "/")
	return address
}

// documentName is the address the document gives a name of the site, empty when it has none.
func documentName(path, name string) string {
	for _, declared := range readDocument(path).Names {
		if declared.Name == name {
			return declared.Address
		}
	}
	return ""
}
