package main

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func readCertificate(path string) *x509.Certificate {
	encoded, err := os.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	block, _ := pem.Decode(encoded)
	if block == nil {
		log.Fatalf("%s holds no certificate", path)
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		log.Fatalf("%s: %v", path, err)
	}
	return certificate
}

// certAddresses prints a line for every certificate under pki that names one
// of the addresses: a control plane that is to move with its machine holds
// none of the machine's own (control-plane.sh).
func certAddresses(pki string, addresses []string) {
	files, _ := filepath.Glob(filepath.Join(pki, "*.crt"))
	etcd, _ := filepath.Glob(filepath.Join(pki, "etcd", "*.crt"))
	for _, file := range append(files, etcd...) {
		for _, ip := range readCertificate(file).IPAddresses {
			if slices.Contains(addresses, ip.String()) {
				fmt.Printf("the certificate %s names %s\n", file, ip)
			}
		}
	}
}

// nameLists are the certificates of a control plane that name the addresses it
// is reached at, each with the list of the ClusterConfiguration kubeadm takes
// the names from: list, in the section at the path section.
var nameLists = []struct {
	certificate string
	section     []string
	list        string
}{
	{"apiserver.crt", []string{"apiServer"}, "certSANs"},
	{"etcd/server.crt", []string{"etcd", "local"}, "serverCertSANs"},
	{"etcd/peer.crt", []string{"etcd", "local"}, "peerCertSANs"},
}

// certSANs serves the certificates phase of upgrade.sh (upgrade-certs.sh): a
// control plane made by hand with kubeadm init, whose node's address is no
// longer the one its cluster was made with. For each of nameLists it prints a
// line "<file> lacks <names>" when the certificate does not name every entry of
// its list or one of the addresses the node is reached at now. Into newConfigFile
// goes the ClusterConfiguration whose lists hold what they held, what the
// certificates name and those addresses, for kubeadm to issue the certificates from.
func certSANs(configFile, pki, newConfigFile string, addresses []string) {
	config := readYAML(configFile)
	for _, names := range nameLists {
		section := config
		for _, key := range names.section {
			section = subsection(section, key)
		}
		wanted := []string{}
		declared, _ := section[names.list].([]interface{})
		for _, name := range declared {
			wanted = append(wanted, fmt.Sprint(name))
		}
		all, lacks := withNames(certifiedNames(readCertificate(filepath.Join(pki, names.certificate))), append(wanted, addresses...))
		if len(lacks) > 0 {
			fmt.Printf("%s lacks %s\n", names.certificate, strings.Join(lacks, " "))
		}
		section[names.list] = all
	}
	if err := os.WriteFile(newConfigFile, toYAML(config), 0o644); err != nil {
		log.Fatal(err)
	}
}

// subsection is the map config holds under key, made when there is none.
func subsection(config map[string]interface{}, key string) map[string]interface{} {
	section, _ := config[key].(map[string]interface{})
	if section == nil {
		section = map[string]interface{}{}
		config[key] = section
	}
	return section
}

// certifiedNames are the names and addresses a certificate is valid for, each once.
func certifiedNames(certificate *x509.Certificate) []string {
	names, _ := withNames(nil, certificate.DNSNames)
	for _, ip := range certificate.IPAddresses {
		names, _ = withNames(names, []string{ip.String()})
	}
	return names
}

// withNames is names with the wanted ones it lacks, and those alone. An address
// is compared in one spelling, as a certificate holds it.
func withNames(names, wanted []string) (all, lacks []string) {
	for _, name := range wanted {
		if ip := net.ParseIP(name); ip != nil {
			name = ip.String()
		}
		if !slices.Contains(names, name) {
			names, lacks = append(names, name), append(lacks, name)
		}
	}
	return names, lacks
}
