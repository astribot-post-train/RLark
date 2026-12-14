package main

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
)

// The certificates phase of upgrade.sh (upgrade-certs.sh): it serves a control
// plane made by hand with kubeadm init, whose node's address changed since.

// certSANs serves a control-plane node whose address is no longer the one its
// cluster was made with. For the API server's certificate and etcd's two it
// prints, on stderr, a line "<file> lacks <names>" when the certificate does
// not name every entry of its list in the ClusterConfiguration or one of the
// addresses the node is reached at now; on stdout the ClusterConfiguration
// whose lists hold what they held, what the certificates name and those
// addresses, for kubeadm to issue the certificates from.
func certSANs(configFile, pki string, addresses []string) {
	config := readYAML(configFile)
	// An address is compared in one spelling, as a certificate holds it.
	spelling := func(name string) string {
		if ip := net.ParseIP(name); ip != nil {
			return ip.String()
		}
		return name
	}
	for _, list := range [][]string{{"apiserver.crt", "apiServer", "certSANs"}, {"etcd/server.crt", "etcd", "local", "serverCertSANs"}, {"etcd/peer.crt", "etcd", "local", "peerCertSANs"}} {
		certificate := readCertificate(filepath.Join(pki, list[0]))
		at := config
		for _, key := range list[1 : len(list)-1] {
			next, _ := at[key].(map[string]interface{})
			if next == nil {
				next = map[string]interface{}{}
				at[key] = next
			}
			at = next
		}
		named, all, lacks := map[string]bool{}, []interface{}{}, []string{}
		add := func(name string) {
			if name = spelling(name); !named[name] {
				named[name] = true
				all = append(all, name)
			}
		}
		for _, name := range certificate.DNSNames {
			add(name)
		}
		for _, ip := range certificate.IPAddresses {
			add(ip.String())
		}
		wanted, _ := at[list[len(list)-1]].([]interface{})
		for _, address := range addresses {
			wanted = append(wanted, address)
		}
		for _, name := range wanted {
			if text := fmt.Sprint(name); !named[spelling(text)] {
				lacks = append(lacks, spelling(text))
				add(text)
			}
		}
		if len(lacks) > 0 {
			fmt.Fprintf(os.Stderr, "%s lacks %s\n", list[0], strings.Join(lacks, " "))
		}
		at[list[len(list)-1]] = all
	}
	printYAML(config)
}
