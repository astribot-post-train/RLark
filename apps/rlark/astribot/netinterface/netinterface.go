// Package netinterface reads this machine's network interfaces.
package netinterface

import (
	"fmt"
	"net"
)

// IPv4Address is the IPv4 address of the network interface name: what listens there is reached through that
// interface's network alone (a node's site tunnel).
func IPv4Address(name string) (string, error) {
	device, err := net.InterfaceByName(name)
	if err != nil {
		return "", err
	}
	addresses, err := device.Addrs()
	if err != nil {
		return "", err
	}
	for _, address := range addresses {
		if network, ok := address.(*net.IPNet); ok && network.IP.To4() != nil {
			return network.IP.String(), nil
		}
	}
	return "", fmt.Errorf("interface %s has no IPv4 address", name)
}
