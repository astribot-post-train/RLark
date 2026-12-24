package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"slices"
	"strings"
	"testing"
)

// certificateFor is a certificate, self-signed, that names the addresses.
func certificateFor(t *testing.T, addresses ...string) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1)}
	for _, address := range addresses {
		template.IPAddresses = append(template.IPAddresses, net.ParseIP(address))
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

// The certificates phase on a node at 10.0.0.2: the certificates that lack it are issued anew, the old ones kept first
// and the way back written, then etcd and the API server are restarted in that order; etcd's peer address is corrected
// on its own; a node whose certificates and member are right is left alone.
func TestTheCertificatesPhase(t *testing.T) {
	const nothing, reissued, corrected = "nothing to do", "issued anew by kubeadm", "peer address https://10.0.0.1:2380 -> https://10.0.0.2:2380"
	for name, test := range map[string]struct {
		certified, registered string
		says, saysNot         []string
	}{
		"all is right":           {"10.0.0.2", "10.0.0.2", []string{nothing}, []string{reissued, "peer address"}},
		"the address changed":    {"10.0.0.1", "10.0.0.1", []string{"apiserver.crt lacks 10.0.0.2", "etcd/peer.crt lacks 10.0.0.2", reissued, corrected}, []string{nothing}},
		"etcd's member is older": {"10.0.0.2", "10.0.0.1", []string{corrected}, []string{nothing, reissued}},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHost(t)
			h.write("etc/kubernetes/manifests/kube-apiserver.yaml", "    kubeadm.kubernetes.io/kube-apiserver.advertise-address.endpoint: 10.0.0.2:6443\n")
			h.write("etc/kubernetes/manifests/etcd.yaml", "    kubeadm.kubernetes.io/etcd.advertise-client-urls: https://10.0.0.2:2379\n    - --name=cp1\n    - --initial-advertise-peer-urls=https://10.0.0.2:2380\n")
			for _, certificate := range []string{"apiserver", "etcd/server", "etcd/peer"} {
				h.write("etc/kubernetes/pki/"+certificate+".crt", certificateFor(t, test.certified))
				h.write("etc/kubernetes/pki/"+certificate+".key", "old")
			}
			h.write("var/lib/etcd/rlark-snapshot-before-certs.db", "")
			h.command("kubectl", `case "$*" in
*"get configmap kubeadm-config"*) printf 'apiVersion: kubeadm.k8s.io/v1beta4\nkind: ClusterConfiguration\n' ;;
*"member list"*) echo "8e9e, started, cp1, https://`+test.registered+`:2380, https://10.0.0.2:2379, false" ;;
*"replace -f"*) cat >/dev/null ;;
esac`)
			h.command("curl", "")
			// Archives are taken of the stand-in for /, and the processes of the static pods are not there to end.
			output, err := h.run(`set -eu; . ./lib.sh; . ./lib-tunnel.sh; . ./lib-etcd.sh; . ./upgrade-certs.sh
tar() { command tar "$1" "$2" -C ` + h.root + ` "$5" "$6"; }
port_pid() { echo "$1"; }; kill() { [ "$1" != -0 ] && echo "kill $*" >> ` + h.path("calls") + `; }
admin() { kubectl "$@"; }
node=cp1 SOCKET=/run/c.sock WATCH=` + h.path("var/lib/rlark/kube-upgrade") + `; phase_certs`)
			if err != nil {
				t.Fatalf("%v\n%s", err, output)
			}
			for _, says := range test.says {
				if !strings.Contains(output, says) {
					t.Errorf("does not say %q:\n%s", says, output)
				}
			}
			for _, says := range test.saysNot {
				if strings.Contains(output, says) {
					t.Errorf("says %q:\n%s", says, output)
				}
			}
			calls := h.calls()
			var ended []string
			for _, call := range strings.Split(calls, "\n") {
				if strings.HasPrefix(call, "kill ") {
					ended = append(ended, call)
				}
			}
			if !strings.Contains(output, reissued) {
				if ended != nil {
					t.Errorf("restarted without a new certificate: %q", ended)
				}
				return
			}
			if want := []string{"kill 2379", "kill 6443", "kill -9 6443"}; !slices.Equal(ended, want) {
				t.Errorf("restarted %q, want %q", ended, want)
			}
			_, undo, _ := strings.Cut(output, "sh "+h.root)
			undo, _, _ = strings.Cut(undo, "\n")
			script, _ := os.ReadFile(h.path(undo))
			if !strings.Contains(string(script), "kill $(port_pid 2379) $(port_pid 6443)") {
				t.Errorf("the way back %q:\n%s", undo, script)
			}
			if snapshot, first := strings.Index(calls, "snapshot save"), strings.Index(calls, "kubeadm init phase certs"); snapshot < 0 || snapshot > first {
				t.Errorf("a certificate was issued before etcd was kept:\n%s", calls)
			}
		})
	}
}
