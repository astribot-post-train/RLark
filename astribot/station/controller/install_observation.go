package controller

import (
	"bufio"
	"bytes"
	"context"
	"crypto/x509"
	_ "embed"
	"encoding/base64"
	"encoding/pem"
	"strings"

	"github.com/rlinf/rlark/astribot/station/sshlogin"
	"golang.org/x/crypto/ssh"
)

//go:embed scripts/install-observation.sh
var installObservationScript string

// installObservation is what the machine says of its installation.
type installObservation struct {
	// Operation is the UID of the operation whose installer ran last; Running
	// whether it still runs; Result its exit status, empty until it ended.
	Operation, Result string
	Running           bool
	// Node is the name the machine is a node under, empty if it is none.
	Node string
	// Failed is the installer's own last word on why it stopped: its FAILED line, or the last lines of its log
	// when it stopped without one (a command of its own that failed).
	Failed string
	// Installer is the digest of the installer the machine holds, where it was asked for.
	Installer string
}

// observeInstall reads on the machine what it says of its installation, with the digest of its installer if asked.
func observeInstall(ctx context.Context, node *ssh.Client, sudo []byte, withInstaller bool) (installObservation, error) {
	script := installObservationScript
	if withInstaller {
		script = sshlogin.Assign("WITH_INSTALLER", "true") + script
	}
	output, err := RunNodeSudoScript(ctx, node, script, sudo)
	return parseInstallObservation(output), err
}

func parseInstallObservation(output []byte) installObservation {
	var seen installObservation
	scanner := bufio.NewScanner(bytes.NewReader(output))
	for scanner.Scan() {
		key, value, _ := strings.Cut(scanner.Text(), "=")
		switch key {
		case "operation":
			seen.Operation = value
		case "unit":
			seen.Running = value == "active" || value == "activating"
		case "result":
			seen.Result = value
		case "certificate":
			seen.Node = nodeOfCertificate(value)
		case "failed":
			seen.Failed = value
		case "installer":
			seen.Installer = value
		}
	}
	return seen
}

// nodeOfCertificate is the node the kubelet's own certificate (a PEM file in
// base64) names, empty without one: the kubelet's kubeconfig names no node.
func nodeOfCertificate(encoded string) string {
	text, _ := base64.StdEncoding.DecodeString(encoded)
	block, _ := pem.Decode(text)
	if block == nil {
		return ""
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(certificate.Subject.CommonName, "system:node:")
}
