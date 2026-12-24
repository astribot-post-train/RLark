package controller

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/memberclient"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/clientcmd"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

const credentialInterval = 30 * time.Second

// MemberCredentialReconciler keeps the address in every member credential at
// what the SiteNetwork declares for the name the credential verifies the API
// by (tls-server-name). A control plane that moves to another machine is one
// changed line of spec.names; the credentials' readers read the Secret for
// every client they make, so they follow without being told.
//
// The address and not the name is what the credential holds because its
// readers run in the management machine's network, whose /etc/hosts a
// container copies once when it starts.
type MemberCredentialReconciler struct {
	Client client.Client
	Reader client.Reader
	// Network is the SiteNetwork.
	Network types.NamespacedName
	// Namespaces hold the kubeconfig Secrets the management plane reaches the member clusters' APIs with.
	Namespaces []string
}

func (r *MemberCredentialReconciler) SetupWithManager(mgr manager.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).Named("member-credentials").
		For(&stationv1alpha1.SiteNetwork{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Complete(r)
}

// Reconcile looks again every credentialInterval: at a credential written since, and at one that could not be kept.
func (r *MemberCredentialReconciler) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	siteNetwork := &stationv1alpha1.SiteNetwork{}
	if req.NamespacedName != r.Network {
		return reconcile.Result{}, nil
	}
	if err := r.Reader.Get(ctx, r.Network, siteNetwork); err != nil {
		return reconcile.Result{}, client.IgnoreNotFound(err)
	}
	if err := r.keep(ctx, siteNetwork.Spec.Names); err != nil {
		log.FromContext(ctx).Error(err, "keep the member credentials")
	}
	return reconcile.Result{RequeueAfter: credentialInterval}, nil
}

// keep moves every credential that is elsewhere; one that cannot be kept is in the error, and the others are kept.
func (r *MemberCredentialReconciler) keep(ctx context.Context, names []stationv1alpha1.SiteNetworkName) error {
	var errs []error
	address := map[string]string{}
	for _, name := range names {
		address[name.Name] = name.Address
	}
	for _, namespace := range r.Namespaces {
		var secrets corev1.SecretList
		if err := r.Reader.List(ctx, &secrets, client.InNamespace(namespace)); err != nil {
			errs = append(errs, fmt.Errorf("list the member credentials of %s: %w", namespace, err))
			continue
		}
		for i := range secrets.Items {
			secret := &secrets.Items[i]
			moved, err := moveCredential(secret, address)
			if err != nil {
				errs = append(errs, fmt.Errorf("the credential %s/%s: %w", namespace, secret.Name, err))
			}
			if !moved {
				continue
			}
			if err := r.Client.Update(ctx, secret); err != nil {
				errs = append(errs, fmt.Errorf("move the credential %s/%s: %w", namespace, secret.Name, err))
			}
		}
	}
	return errors.Join(errs...)
}

// moveCredential points the kubeconfig a Secret holds, if it holds one, at the address of the name it verifies the
// API by, and says whether it was at another.
func moveCredential(secret *corev1.Secret, address map[string]string) (bool, error) {
	kubeconfig, isCredential := secret.Data[memberclient.KubeconfigKey]
	if !isCredential {
		return false, nil
	}
	config, err := clientcmd.Load(kubeconfig)
	if err != nil {
		return false, err
	}
	moved := false
	for _, api := range config.Clusters {
		to, named := address[api.TLSServerName]
		server, err := url.Parse(api.Server)
		if !named || err != nil || server.Hostname() == to {
			continue
		}
		server.Host = net.JoinHostPort(to, server.Port())
		api.Server, moved = server.String(), true
	}
	if !moved {
		return false, nil
	}
	if kubeconfig, err = clientcmd.Write(*config); err != nil {
		return false, err
	}
	secret.Data[memberclient.KubeconfigKey] = kubeconfig
	return true, nil
}
