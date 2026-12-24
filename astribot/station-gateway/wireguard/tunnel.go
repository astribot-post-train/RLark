// Package wireguard reconciles the node's WireGuard interface with the document.
package wireguard

import (
	"errors"
	"fmt"

	"github.com/rlinf/rlark/astribot/station-gateway/config"
	"github.com/rlinf/rlark/astribot/station-gateway/routes"
	"github.com/vishvananda/netlink"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

const owner = "rlark-station-gateway/v1"

// Interface is the node's WireGuard interface, reconciled pass after pass.
type Interface struct {
	Key    wgtypes.Key
	redial redial
}

// owned is whether the interface is the WireGuard device this program made and marked.
func owned(link netlink.Link) bool {
	return link.Type() == "wireguard" && link.Attrs().Alias == owner
}

// ownInterface returns the WireGuard interface of d, created and marked as
// this program's when it is not there, and refuses one this program did not
// make or that has another address.
func ownInterface(d *config.Desired) (netlink.Link, error) {
	link, err := netlink.LinkByName(d.Interface)
	var notFound netlink.LinkNotFoundError
	if errors.As(err, &notFound) {
		link = &netlink.GenericLink{LinkAttrs: netlink.LinkAttrs{Name: d.Interface, Alias: owner}, LinkType: "wireguard"}
		if err = netlink.LinkAdd(link); err != nil {
			return nil, fmt.Errorf("create interface: %w", err)
		}
		// Some kernels ignore IFLA_IFALIAS in RTM_NEWLINK, so the alias is
		// set again, only after this program's own exclusive creation.
		if err = netlink.LinkSetAlias(link, owner); err != nil {
			return nil, fmt.Errorf("mark new interface: %w", err)
		}
		// Read back: the check below then sees whether the kernel kept it.
		if link, err = netlink.LinkByName(d.Interface); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if !owned(link) {
		return nil, fmt.Errorf("interface %s is not owned by station gateway", d.Interface)
	}
	// Never add a new address alongside an existing one: address migration
	// requires a separate interface and an independently verified path.
	addresses, err := netlink.AddrList(link, netlink.FAMILY_V4)
	if err != nil {
		return nil, fmt.Errorf("inspect interface addresses: %w", err)
	}
	for _, address := range addresses {
		if address.IPNet.String() != d.Address.IPNet.String() {
			return nil, fmt.Errorf("interface %s has a different IPv4 address; use a new interface for migration", d.Interface)
		}
	}
	return link, nil
}

// Apply reconciles the kernel with d, and removes the routes it installed on
// its own interface that d no longer lists.
func (i *Interface) Apply(d *config.Desired) error {
	if d.PublicKey != (wgtypes.Key{}) && d.PublicKey != i.Key.PublicKey() {
		return errors.New("configured interface public key does not match the host key")
	}
	link, err := ownInterface(d)
	if err != nil {
		return err
	}
	if err = routes.ApplyUplinks(d.Uplinks); err != nil {
		return err
	}
	// The routes are read before the device is touched.
	existing, stale, err := routes.InTunnel(link, d.Routes)
	if err != nil {
		return err
	}
	if err = i.configureDevice(d); err != nil {
		return err
	}
	if err = netlink.LinkSetMTU(link, d.MTU); err != nil {
		return err
	}
	if err = netlink.AddrReplace(link, d.Address); err != nil {
		return err
	}
	if err = netlink.LinkSetUp(link); err != nil {
		return err
	}
	return routes.ReplaceInTunnel(link, d.Routes, existing, stale)
}

// Remove removes the WireGuard device this program made and says what came of
// it; the Apply that follows makes it anew, and dials afresh.
func (i *Interface) Remove(name string) string {
	l, err := netlink.LinkByName(name)
	var notFound netlink.LinkNotFoundError
	switch {
	case errors.As(err, &notFound):
		return "no device to make anew"
	case err != nil:
		return err.Error()
	case !owned(l):
		return fmt.Sprintf("%s is not this program's", name)
	}
	if err := netlink.LinkDel(l); err != nil {
		return err.Error()
	}
	i.redial = redial{}
	return name + " removed, made anew by this pass"
}
