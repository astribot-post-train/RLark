package storageconfig

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/rlinf/rlark/apps/rlark/astribot/storageref"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
)

const DeclarationVersion = "v1"

// Class is a storage's primary declaration: the id its objects are named by,
// its stored fields, and the Secret they were read from.
type Class struct {
	ID     string
	Stored StoredClass
	Secret *v1.Secret
}

var replicationNamePattern = regexp.MustCompile(`^(sc-[0-9a-f]{16})-replication$`)

func ClassFromSecret(secret *v1.Secret) (Class, error) {
	name := replicationNamePattern.FindStringSubmatch(secret.Name)
	if name == nil {
		return Class{}, fmt.Errorf("secret %q is not a storage class replication", secret.Name)
	}
	class := Class{ID: name[1], Secret: secret}
	if err := json.Unmarshal(secret.Data["storageclass"], &class.Stored); err != nil {
		return Class{}, fmt.Errorf("decode stored storage class: %w", err)
	}
	return class, nil
}

func ListClassSecrets(ctx context.Context, rawClient kubernetes.Interface, namespace string) ([]v1.Secret, error) {
	secrets, err := rawClient.CoreV1().Secrets(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: labels.Set{ReplicationLabel: "true"}.AsSelector().String(),
	})
	if err != nil {
		return nil, err
	}
	return secrets.Items, nil
}

func ClassByName(ctx context.Context, rawClient kubernetes.Interface, namespace, name string) (Class, error) {
	secrets, err := ListClassSecrets(ctx, rawClient, namespace)
	if err != nil {
		return Class{}, err
	}
	for i := range secrets {
		if class, err := ClassFromSecret(&secrets[i]); err == nil && class.Stored.Name == name {
			return class, nil
		}
	}
	return Class{}, errors.NewNotFound(v1.Resource("secrets"), name)
}

var ErrClassIDAllocation = stderrors.New("failed to allocate storage class id")

// CreateClass allocates a stable internal identity and persists the primary declaration.
func CreateClass(ctx context.Context, client kubernetes.Interface, namespace string, stored StoredClass, actor string) (Class, error) {
	for range 3 {
		id := "sc-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
		secret, err := RenderReplication(namespace, id, stored)
		if err != nil {
			return Class{}, err
		}
		tenant.SetIdentity(secret, tenant.DefaultID, actor)
		created, err := client.CoreV1().Secrets(namespace).Create(ctx, secret, metav1.CreateOptions{})
		if errors.IsAlreadyExists(err) {
			continue
		}
		return Class{ID: id, Stored: stored, Secret: created}, err
	}
	return Class{}, ErrClassIDAllocation
}

// UpdateClass writes the edited class.Stored only if the declaration read for the edit is still current.
func UpdateClass(ctx context.Context, client kubernetes.Interface, class Class) error {
	rebuilt, err := RenderReplication(class.Secret.Namespace, class.ID, class.Stored)
	if err != nil {
		return err
	}
	update := class.Secret.DeepCopy()
	update.Data = rebuilt.Data
	_, err = client.CoreV1().Secrets(update.Namespace).Update(ctx, update, metav1.UpdateOptions{})
	return err
}

// DeleteDeclaration removes the exact declaration, primary or endpoint, that the caller read.
func DeleteDeclaration(ctx context.Context, client kubernetes.Interface, identity *v1.Secret) error {
	options := metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &identity.UID, ResourceVersion: &identity.ResourceVersion}}
	return client.CoreV1().Secrets(identity.Namespace).Delete(ctx, identity.Name, options)
}

// AddClusterToSiteClasses extends only S3 classes shared by all other clusters.
// A concurrent storage edit is re-read before computing the new membership.
func AddClusterToSiteClasses(
	ctx context.Context, client kubernetes.Interface, namespace, cluster string, others []string,
) ([]string, error) {
	secrets, err := ListClassSecrets(ctx, client, namespace)
	if err != nil {
		return nil, fmt.Errorf("list storages: %w", err)
	}
	var added []string
	for i := range secrets {
		identity := &secrets[i]
		var included string
		err := retry.RetryOnConflict(retry.DefaultRetry, func() (err error) {
			included, err = addClusterToClass(ctx, client, namespace, cluster, others, identity)
			return err
		})
		if err != nil {
			return nil, fmt.Errorf("give storage declaration %s to %s: %w", identity.Name, cluster, err)
		}
		if included != "" {
			added = append(added, included)
		}
	}
	return added, nil
}

// addClusterToClass re-reads one declaration and, when it is an S3 class every
// other cluster already uses, adds cluster to it and syncs its endpoints. It
// returns the storage name when the class reaches cluster.
func addClusterToClass(
	ctx context.Context, client kubernetes.Interface, namespace, cluster string, others []string, identity *v1.Secret,
) (string, error) {
	current, err := client.CoreV1().Secrets(namespace).Get(ctx, identity.Name, metav1.GetOptions{})
	if errors.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if current.UID != identity.UID || current.DeletionTimestamp != nil {
		return "", nil
	}
	class, err := ClassFromSecret(current)
	if err != nil {
		return "", err
	}
	stored := &class.Stored
	if stored.Type != storageref.TypeS3 {
		return "", nil
	}
	if !slices.Contains(stored.Clusters, cluster) {
		lacks := func(other string) bool { return !slices.Contains(stored.Clusters, other) }
		if slices.ContainsFunc(others, lacks) {
			return "", nil
		}
		stored.Clusters = append(stored.Clusters, cluster)
		if stored.MountEndpoint != "" && stored.MountEndpoint != stored.Endpoint {
			if stored.ClusterMountEndpoints == nil {
				stored.ClusterMountEndpoints = map[string]string{}
			}
			stored.ClusterMountEndpoints[cluster] = stored.Endpoint
		}
		if err := UpdateClass(ctx, client, class); err != nil {
			return "", err
		}
	}
	if err := SyncEndpointSecrets(ctx, client, class); err != nil {
		return "", err
	}
	return stored.Name, nil
}

// RerenderClasses rewrites every storage declaration whose rendered
// objects are not what this Gateway renders from its stored fields. A storage
// is otherwise rendered only when it is created or edited, so a change in the
// render (reclaim policy, mount options of a profile) would reach existing
// storages one manual edit at a time. One storage failing does not stop the rest.
func RerenderClasses(ctx context.Context, client kubernetes.Interface, namespace string) {
	logger := log.FromContext(ctx)
	secrets, err := ListClassSecrets(ctx, client, namespace)
	if err != nil {
		logger.Error(err, "list storage class replications to re-render")
		return
	}
	for i := range secrets {
		secret := &secrets[i]
		class, err := ClassFromSecret(secret)
		if err != nil {
			logger.Error(err, "skip re-rendering storage class", "secret", secret.Name)
			continue
		}
		rebuilt, err := RenderReplication(secret.Namespace, class.ID, class.Stored)
		if err != nil {
			logger.Error(err, "re-render storage class", "storage", class.Stored.Name)
			continue
		}
		if err := SyncEndpointSecrets(ctx, client, class); err != nil {
			logger.Error(err, "re-render storage endpoint declarations", "storage", class.Stored.Name)
		}
		if sameRender(secret.Data, rebuilt.Data) {
			continue
		}
		secret.Data = rebuilt.Data
		if _, err := client.CoreV1().Secrets(secret.Namespace).Update(ctx, secret, metav1.UpdateOptions{}); err != nil {
			logger.Error(err, "update re-rendered storage class", "storage", class.Stored.Name)
			continue
		}
		logger.Info("re-rendered storage class", "storage", class.Stored.Name, "storageClass", class.ID)
	}
}
