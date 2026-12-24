package main

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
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
