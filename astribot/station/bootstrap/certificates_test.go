package main

import (
	"crypto/x509"
	"net"
	"slices"
	"testing"
)

// The names a certificate is issued anew with: what it named, what its list declares and the node's addresses, each
// once and in one spelling; it lacks those it did not name.
func TestTheNamesACertificateLacks(t *testing.T) {
	named := certifiedNames(&x509.Certificate{DNSNames: []string{"cp", "kubernetes"}, IPAddresses: []net.IP{net.IPv4(10, 0, 0, 1), net.ParseIP("fd00::1")}})
	all, lacks := withNames(named, []string{"cp", "FD00:0::1", "10.0.0.2", "10.0.0.2"})
	if want := []string{"cp", "kubernetes", "10.0.0.1", "fd00::1", "10.0.0.2"}; !slices.Equal(all, want) {
		t.Errorf("names %q, want %q", all, want)
	}
	if want := []string{"10.0.0.2"}; !slices.Equal(lacks, want) {
		t.Errorf("lacks %q, want %q", lacks, want)
	}
}
