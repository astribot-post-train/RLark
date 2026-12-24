package rlarkctl

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/spf13/cobra"
)

const siteNetwork = "/api/v1/station/site-network"

// networkRelay turns relaying on or off for a public hub. It rewrites the whole declared node list, and the write fails
// if someone else changed the list after it was read.
func (o *options) networkRelay() *cobra.Command {
	return &cobra.Command{
		Use: "relay <cluster> <node> <on|off>", Short: "Turn a public hub's relaying on or off", Args: cobra.MatchAll(cobra.ExactArgs(3), endsOnOrOff),
		RunE: o.api(func(cmd *cobra.Command, c *client, args []string) error {
			spec, err := c.call(cmd.Context(), http.MethodGet, siteNetwork+"/spec", nil)
			if err != nil {
				return err
			}
			declared, _ := lookup(spec, "nodes").([]any)
			found := where(declared, map[string]string{"clusterID": args[0], "nodeName": args[1]})
			if len(found) != 1 {
				return fmt.Errorf("the site network declares %d nodes %s of %s", len(found), args[1], args[0])
			}
			endpoints, _ := lookup(found[0], "endpoints").([]any)
			if len(where(endpoints, map[string]string{"scope": "Public"})) == 0 {
				return errors.New("that node has no public endpoint")
			}
			if err := o.confirm(cmd, "Turn the relaying of "+args[1]+" of "+args[0]+" "+args[2]+": links through it change."); err != nil {
				return err
			}
			found[0].(map[string]any)["relay"] = args[2] == "on"
			body := map[string]any{"resourceVersion": lookup(spec, "resourceVersion"), "nodes": declared}
			_, err = c.call(cmd.Context(), http.MethodPut, siteNetwork+"/spec", body)
			return err
		}),
	}
}

func endsOnOrOff(_ *cobra.Command, args []string) error {
	if last := args[len(args)-1]; last != "on" && last != "off" {
		return fmt.Errorf("%q is not on or off", last)
	}
	return nil
}

// networkDiscovery replaces a site's discovery settings; the write fails if someone changed them since they were read.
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
			what := "Replace"
			if off {
				what = "Take away"
			}
			c, err := o.client()
			if err != nil {
				return err
			}
			network, err := c.call(cmd.Context(), http.MethodGet, siteNetwork, nil)
			if err != nil {
				return err
			}
			shown, _ := json.Marshal(settings)
			if err := o.confirm(cmd, what+" the discovery settings of "+args[0]+": "+string(shown)); err != nil {
				return err
			}
			body := map[string]any{"resourceVersion": lookup(network, "resourceVersion"), "discovery": settings}
			_, err = c.call(cmd.Context(), http.MethodPut, siteNetwork+"/sites/"+url.PathEscape(args[0])+"/discovery", body)
			return err
		},
	}
	cmd.Flags().StringVarP(&data, "data", "d", "", "The settings, JSON or YAML")
	cmd.Flags().StringVarP(&file, "file", "f", "", "A file with the settings (-: standard input)")
	cmd.Flags().BoolVar(&off, "off", false, "Take the settings away")
	cmd.MarkFlagsMutuallyExclusive("data", "file", "off")
	cmd.MarkFlagsOneRequired("data", "file", "off")
	return cmd
}
