package identity

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/spf13/cobra"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

// Command gives the management plane's clients identities of their own.
func Command() *cobra.Command {
	var o identityOptions
	cmd := &cobra.Command{
		Use:   "identity",
		Short: "Give each client of the management plane (kcp) an identity of its own",
		Long: `Each client of the management plane gets a ServiceAccount in kcp's root workspace, the permissions it
needs and a token kcp signs with its service-account key. Unlike the administrator's credential, which kcp
writes anew at every start, the tokens stay valid when kcp restarts.

The credentials go where the components read them:
  --output-dir DIR          <DIR>/<component>/{kubeconfig,token}, for components started by docker compose
  --cluster-kubeconfig F    Secrets rlark-<component>-kcp in --namespace of that cluster (rlarkadm's Kubernetes mode)
  --station                 Station's credentials too, into --output-dir (Station's API and controller run by docker)
  --station-operator        Issue only the two companion credentials after station operator RBAC is applied

A component reads its token from the file beside its kubeconfig and reads it again within a minute when it
changes, so a rotation needs no restart.`,
	}
	o.flags(cmd)
	cmd.AddCommand(&cobra.Command{
		Use:   "issue",
		Short: "Make every identity and write its credential (again); a token already issued is kept",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := o.open()
			if err != nil {
				return err
			}
			_, err = p.give(cmd.Context(), "token", Issue)
			return err
		},
	})
	var grace time.Duration
	rotate := &cobra.Command{
		Use:   "rotate",
		Short: "Give every identity a new token, then retire the old ones once the components have read the new one",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := o.open()
			if err != nil {
				return err
			}
			return p.rotate(cmd.Context(), grace)
		},
	}
	// A Pod sees a changed Secret within about a minute, and a client reads its token file again every minute.
	rotate.Flags().DurationVar(&grace, "grace", 3*time.Minute, "How long the old tokens stay valid after the new one is written")
	cmd.AddCommand(rotate)
	return cmd
}

type identityOptions struct {
	kcpKubeconfig     string
	kcpServer         string
	outputDir         string
	clusterKubeconfig string
	namespace         string
	station           bool
	stationOperator   bool
	only              []string
}

func (o *identityOptions) flags(cmd *cobra.Command) {
	f := cmd.PersistentFlags()
	f.StringVar(&o.kcpKubeconfig, "kcp-kubeconfig", "", "kcp's administrator kubeconfig, as kcp wrote it at this start (read once, given to no component)")
	f.StringVar(&o.kcpServer, "kcp-server", "", "kcp's address as the components reach it, e.g. https://kcp:6443 (default: the administrator kubeconfig's)")
	f.StringVar(&o.outputDir, "output-dir", "", "Write the RLark components' credentials under this directory")
	f.StringVar(&o.clusterKubeconfig, "cluster-kubeconfig", "", "Write the RLark components' credentials as Secrets into this cluster")
	f.StringVar(&o.namespace, "namespace", "rlark-system", "Namespace of the Secrets written with --cluster-kubeconfig")
	f.BoolVar(&o.stationOperator, "station-operator", false, "Issue only the dedicated station operator KCP accounts into --output-dir")
	f.BoolVar(&o.station, "station", false, "Also write Station's credentials into --output-dir")
	f.StringSliceVar(&o.only, "component", nil, "Only these components (default: all that have somewhere to go)")
}

// plane is the management plane whose components are given credentials.
type plane struct {
	kcp        kubernetes.Interface
	server     string
	ca         []byte
	components []Component
	store      Store
}

// issuer is Issue or Rotate.
type issuer func(ctx context.Context, kcp kubernetes.Interface, c Component, server string, ca []byte) (*Credential, error)

// give stores a credential of every component, which it calls by what, and returns their token Secrets.
func (p *plane) give(ctx context.Context, what string, credentialOf issuer) ([]string, error) {
	secrets := make([]string, len(p.components))
	for i, c := range p.components {
		cred, err := credentialOf(ctx, p.kcp, c, p.server, p.ca)
		if err == nil {
			err = p.store.Put(ctx, c, cred)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", c.Name, err)
		}
		fmt.Printf("%s: %s %s, in %s\n", c.Name, what, cred.Secret, p.store.Where(c))
		secrets[i] = cred.Secret
	}
	return secrets, nil
}

// rotate gives every component a new token first; the old ones are retired together, once, after the grace period.
func (p *plane) rotate(ctx context.Context, grace time.Duration) error {
	current, err := p.give(ctx, "new token", Rotate)
	if err != nil {
		return err
	}
	fmt.Printf("the old tokens are retired in %s\n", grace)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(grace):
	}
	for i, c := range p.components {
		retired, err := Retire(ctx, p.kcp, c, current[i])
		if err != nil {
			return fmt.Errorf("%s: %w", c.Name, err)
		}
		fmt.Printf("%s: retired %v\n", c.Name, retired)
	}
	return nil
}

func (o *identityOptions) check() error {
	if o.kcpKubeconfig == "" {
		return fmt.Errorf("--kcp-kubeconfig is required")
	}
	if (o.outputDir == "") == (o.clusterKubeconfig == "") {
		return fmt.Errorf("give one of --output-dir and --cluster-kubeconfig")
	}
	if (o.station || o.stationOperator) && o.outputDir == "" {
		return fmt.Errorf("station identities write into --output-dir")
	}
	if o.station && o.stationOperator {
		return fmt.Errorf("choose one station identity set")
	}
	return nil
}

// open checks the options and connects to the management plane as its administrator.
func (o *identityOptions) open() (*plane, error) {
	if err := o.check(); err != nil {
		return nil, err
	}
	admin, err := clientcmd.LoadFromFile(o.kcpKubeconfig)
	if err != nil {
		return nil, err
	}
	// The root workspace: kcp's administrator kubeconfig names its context "root".
	config, err := clientcmd.NewNonInteractiveClientConfig(*admin, RootContext, &clientcmd.ConfigOverrides{}, nil).ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("context %q of %s: %w", RootContext, o.kcpKubeconfig, err)
	}
	server, err := Server(config.Host, o.kcpServer)
	if err != nil {
		return nil, err
	}
	kcp, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, err
	}

	components, store := RLark(), Store(Dir(o.outputDir))
	switch {
	case o.stationOperator:
		components = StationOperator()
	case o.station:
		components = append(components, Station()...)
	case o.clusterKubeconfig != "":
		cluster, err := clusterClient(o.clusterKubeconfig)
		if err != nil {
			return nil, err
		}
		store = Secrets{Client: cluster, Namespace: o.namespace}
	}
	if len(o.only) > 0 {
		components = slices.DeleteFunc(components, func(c Component) bool { return !slices.Contains(o.only, c.Name) })
	}
	return &plane{kcp: kcp, server: server, ca: config.CAData, components: components, store: store}, nil
}

func clusterClient(path string) (kubernetes.Interface, error) {
	config, err := clientcmd.BuildConfigFromFlags("", path)
	if err != nil {
		return nil, err
	}
	return kubernetes.NewForConfig(config)
}
