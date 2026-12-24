package rlarkctl

import (
	"cmp"
	"fmt"
	"net/http"
	"net/url"

	"github.com/spf13/cobra"
)

// addonConfigure changes some of an add-on's values and, with --version, its version; the API replaces them all.
func (o *options) addonConfigure() *cobra.Command {
	var version, values string
	cmd := &cobra.Command{
		Use: "configure <cluster> <name>", Short: "Change an installed add-on's version or some of its values", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			address := "/api/v1/clusters/" + url.PathEscape(args[0]) + "/addons/" + url.PathEscape(args[1])
			installed, err := c.call(cmd.Context(), http.MethodGet, address, nil)
			if err != nil {
				return err
			}
			set := map[string]any{}
			if values != "" {
				changed, err := fieldValue("map", values)
				if err != nil {
					return err
				}
				set = changed.(map[string]any)
			}
			was := text(installed, "data.spec.version")
			if err := o.confirm(cmd, fmt.Sprintf("Configure %s of %s: version %s to %s, values %v", args[1], args[0], was, cmp.Or(version, was), values)); err != nil {
				return err
			}
			// Someone else may have configured it while the question waited.
			if installed, err = c.call(cmd.Context(), http.MethodGet, address, nil); err != nil {
				return err
			}
			kept, _ := lookup(installed, "data.spec.values").(map[string]any)
			body := map[string]any{"addonName": text(installed, "data.spec.addonName"), "version": cmp.Or(version, text(installed, "data.spec.version")), "values": merge(kept, set)}
			_, err = c.call(cmd.Context(), http.MethodPut, address, body)
			return err
		},
	}
	cmd.Flags().StringVar(&version, "version", "", "The version to bring it to (default: the one it has)")
	cmd.Flags().StringVar(&values, "values", "", "The values to change (key=value,… or a JSON object); the others stay")
	return cmd
}
