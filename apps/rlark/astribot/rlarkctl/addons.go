package rlarkctl

import (
	"cmp"
	"fmt"
	"net/http"
	"net/url"

	"github.com/spf13/cobra"
)

// installedAddon is what a change of an installed add-on starts from.
type installedAddon struct {
	Data struct {
		Spec struct {
			AddonName string         `json:"addonName"`
			Version   string         `json:"version"`
			Values    map[string]any `json:"values"`
		} `json:"spec"`
	} `json:"data"`
}

// addonConfigure changes some of an add-on's values and, with --version, its version; the API replaces them all.
func (o *options) addonConfigure() *cobra.Command {
	var version, values string
	cmd := &cobra.Command{
		Use: "configure <cluster> <name>", Short: "Change an installed add-on's version or some of its values", Args: cobra.ExactArgs(2),
		RunE: o.api(func(cmd *cobra.Command, c *client, args []string) error {
			address := clusters + "/" + url.PathEscape(args[0]) + "/addons/" + url.PathEscape(args[1])
			installed, err := read[installedAddon](cmd.Context(), c, address)
			if err != nil {
				return err
			}
			set := map[string]any{}
			if values != "" {
				if set, err = keyValues(values); err != nil {
					return err
				}
			}
			was := installed.Data.Spec.Version
			if err := o.confirm(cmd, fmt.Sprintf("Configure %s of %s: version %s to %s, values %v", args[1], args[0], was, cmp.Or(version, was), values)); err != nil {
				return err
			}
			// Someone else may have configured it while the question waited.
			if installed, err = read[installedAddon](cmd.Context(), c, address); err != nil {
				return err
			}
			spec := installed.Data.Spec
			body := map[string]any{"addonName": spec.AddonName, "version": cmp.Or(version, spec.Version), "values": merge(spec.Values, set)}
			_, err = c.call(cmd.Context(), http.MethodPut, address, body)
			return err
		}),
	}
	cmd.Flags().StringVar(&version, "version", "", "The version to bring it to (default: the one it has)")
	cmd.Flags().StringVar(&values, "values", "", "The values to change (key=value,… or a JSON object); the others stay")
	return cmd
}
