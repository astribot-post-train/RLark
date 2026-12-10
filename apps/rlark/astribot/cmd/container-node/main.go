// container-node makes a machine that cannot run a kubelet a node of an RLark
// member cluster (package containernode):
//
//	container-node --config <file>             join and serve the node
//	container-node public-key --config <file>  print the WireGuard public key to declare in SiteNetwork.spec.nodes
package main

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/rlinf/rlark/apps/rlark/astribot/containernode"
	"github.com/spf13/cobra"
)

func main() {
	var path string
	cmd := &cobra.Command{
		Use:   "container-node",
		Short: "Run a machine without a kubelet as a node of its RLark member cluster",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := containernode.LoadConfig(path)
			if err != nil {
				return err
			}
			ctx, cancel := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer cancel()
			return containernode.Run(ctx, cfg)
		},
	}
	cmd.PersistentFlags().StringVar(&path, "config", "", "The node's config file, beside its state on shared storage")
	_ = cmd.MarkPersistentFlagRequired("config")
	cmd.AddCommand(&cobra.Command{
		Use:   "public-key",
		Short: "Print the node's WireGuard public key, creating its key the first time",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			cfg, err := containernode.LoadConfig(path)
			if err != nil {
				return err
			}
			key, err := containernode.PublicKey(cfg)
			if err != nil {
				return err
			}
			fmt.Println(key)
			return nil
		},
	})
	if err := cmd.Execute(); err != nil {
		os.Exit(1)
	}
}
