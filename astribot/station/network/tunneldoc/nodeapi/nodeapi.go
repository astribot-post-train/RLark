// Package nodeapi is what a machine and Station API (apps/rlark/astribot/stationapi) say to each other without a Pod:
// the redeemed code of a machine that is no node yet, and what a node's station-gateway tells under its WireGuard key.
// Station API refuses a field it does not know, so one that serves a new field is rolled out before what sends it.
package nodeapi

// ProofLabel begins what a node's proof of its key is an HMAC of; the
// challenge follows it.
const ProofLabel = "rlark station network document v1"

// MaxLinkActions is how many of its last actions a Link keeps.
const MaxLinkActions = 10

// Link is the record a node keeps of its tunnel: the state since when, the
// uplink it was last reached through, the steps taken in this outage, the
// restart asked for last, and the last actions. Times are Unix seconds of the
// node's clock.
type Link struct {
	State string `json:"state"`
	// RLarkLost is whether Station API has stopped answering the node.
	RLarkLost bool   `json:"rlarkLost,omitempty"`
	Since     int64  `json:"since"`
	Uplink    string `json:"uplink,omitempty"`
	// RestartOwner is what restarts the machine when its tunnel stays down
	// ("": a person), kept here so RLark knows it before an outage.
	RestartOwner string       `json:"restartOwner,omitempty"`
	Done         []string     `json:"done,omitempty"`
	Restarts     int          `json:"restarts"`
	Restart      *LinkRestart `json:"restart,omitempty"`
	Actions      []LinkAction `json:"actions"`
}

type LinkRestart struct {
	ID  int    `json:"id"`
	At  int64  `json:"at"`
	Why string `json:"why"`
}

type LinkAction struct {
	At     int64  `json:"at"`
	Step   string `json:"step"`
	Result string `json:"result"`
}

// MaxHosts is how many hosts one report of a discovery scan holds.
const MaxHosts = 256

// Host is a host a hub saw show a host key: one it looks for (the factory's
// of a machine that has not joined, or the one a machine's entry device was
// given when it joined), or any when the scan includes unclassified hosts.
// Nothing but its key was asked of it.
type Host struct {
	Address string `json:"address"`
	Port    int    `json:"port"`
	// MAC is the host's hardware address: what stays when its lease changes.
	// Empty for a host behind a router (a declared range the hub is not on).
	MAC              string `json:"mac"`
	HostKey          string `json:"host_key"`
	HostKeyAlgorithm string `json:"host_key_algorithm,omitempty"`
	Banner           string `json:"ssh_banner,omitempty"`
	Unclassified     bool   `json:"unclassified,omitempty"`
}
