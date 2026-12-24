package rlarkctl

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"

	station "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/spf13/cobra"
)

const siteNetwork = "/api/v1/station/site-network"

func (o *options) networkRelay() *cobra.Command {
	return &cobra.Command{
		Use: "relay <cluster> <node> <on|off>", Short: "Turn a public hub's relaying on or off",
		Args: cobra.MatchAll(cobra.ExactArgs(3), endsOnOrOff),
		RunE: o.api(func(cmd *cobra.Command, c *client, args []string) error {
			return o.setRelay(cmd, c, args[0], args[1], args[2])
		}),
	}
}

// setRelay turns relaying on or off for a public hub. It writes the whole declared node list back as it was answered, so
// that what a newer Gateway declares and this program does not know stays, and the write fails if someone else changed the list after it was read.
func (o *options) setRelay(cmd *cobra.Command, c *client, cluster, node, state string) error {
	spec, err := c.call(cmd.Context(), http.MethodGet, siteNetwork+"/spec", nil)
	if err != nil {
		return err
	}
	declared := rowsAt("nodes")(spec)
	nodes, err := typed[[]station.SiteNetworkNode](declared)
	if err != nil {
		return err
	}
	at, err := publicHub(nodes, cluster, node)
	if err != nil {
		return err
	}
	if err := o.confirm(cmd, "Turn the relaying of "+node+" of "+cluster+" "+state+": links through it change."); err != nil {
		return err
	}
	declared[at].(object)["relay"] = state == "on"
	body := object{"resourceVersion": lookup(spec, "resourceVersion"), "nodes": declared}
	_, err = c.call(cmd.Context(), http.MethodPut, siteNetwork+"/spec", body)
	return err
}

// publicHub is the index of the declared node of that name, which has to have a public endpoint.
func publicHub(declared []station.SiteNetworkNode, cluster, name string) (int, error) {
	var found []int
	for i, node := range declared {
		if node.ClusterID == cluster && node.NodeName == name {
			found = append(found, i)
		}
	}
	if len(found) != 1 {
		return 0, fmt.Errorf("the site network declares %d nodes %s of %s", len(found), name, cluster)
	}
	isPublic := func(endpoint station.SiteNetworkEndpoint) bool { return endpoint.Scope == "Public" }
	if !slices.ContainsFunc(declared[found[0]].Endpoints, isPublic) {
		return 0, errors.New("that node has no public endpoint")
	}
	return found[0], nil
}

func endsOnOrOff(_ *cobra.Command, args []string) error {
	if last := args[len(args)-1]; last != "on" && last != "off" {
		return fmt.Errorf("%q is not on or off", last)
	}
	return nil
}

func (o *options) networkDiscovery() *cobra.Command {
	var data, file string
	var off bool
	cmd := &cobra.Command{
		Use: "discovery <site>", Args: cobra.ExactArgs(1),
		Short: "Replace a site's discovery settings with JSON from --data or --file (shaped as in network get), or remove them with --off",
		Example: `  rlarkctl network discovery <site> -d '` +
			`{"enabled":true,"ranges":["10.0.0.0/24"],"intervalSeconds":60,"from":{"clusterID":"<cluster>","nodeName":"<hub>"}}'`,
		RunE: func(cmd *cobra.Command, args []string) error {
			settings, err := readBody(cmd, data, file)
			if err != nil {
				return err
			}
			if !off && settings == nil {
				return errors.New("give the settings, or --off to take them away")
			}
			return o.setDiscovery(cmd, args[0], settings)
		},
	}
	cmd.Flags().StringVarP(&data, "data", "d", "", "The settings, JSON or YAML")
	cmd.Flags().StringVarP(&file, "file", "f", "", "A file with the settings (-: standard input)")
	cmd.Flags().BoolVar(&off, "off", false, "Take the settings away")
	cmd.MarkFlagsMutuallyExclusive("data", "file", "off")
	cmd.MarkFlagsOneRequired("data", "file", "off")
	return cmd
}

// setDiscovery replaces a site's discovery settings, or without any takes them away; the write fails if someone changed
// them since they were read.
func (o *options) setDiscovery(cmd *cobra.Command, site string, settings object) error {
	c, err := o.client()
	if err != nil {
		return err
	}
	network, err := read[struct{ ResourceVersion string }](cmd.Context(), c, siteNetwork)
	if err != nil {
		return err
	}
	what := "Replace"
	if settings == nil {
		what = "Take away"
	}
	shown, _ := json.Marshal(settings)
	if err := o.confirm(cmd, what+" the discovery settings of "+site+": "+string(shown)); err != nil {
		return err
	}
	body := object{"resourceVersion": network.ResourceVersion, "discovery": settings}
	_, err = c.call(cmd.Context(), http.MethodPut, siteNetwork+"/sites/"+url.PathEscape(site)+"/discovery", body)
	return err
}
