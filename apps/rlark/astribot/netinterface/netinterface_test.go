package netinterface

import "testing"

func TestIPv4AddressIsTheInterfaces(t *testing.T) {
	if address, err := IPv4Address("lo"); err != nil || address != "127.0.0.1" {
		t.Errorf("lo: %q, %v", address, err)
	}
	if _, err := IPv4Address("no-such-interface"); err == nil {
		t.Error("an interface that does not exist")
	}
}
