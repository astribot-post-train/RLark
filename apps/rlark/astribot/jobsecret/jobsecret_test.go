package jobsecret

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	stationjobsecret "github.com/rlinf/rlark/astribot/station/jobsecret"
)

func testStore() (Store, *fake.Clientset) {
	client := fake.NewSimpleClientset()
	return Store{Secrets: client.CoreV1().Secrets("management"), Namespace: "management"}, client
}

// Two clusters provisioned at once each add themselves to the site's registry secret.
func TestDistributeKeepsAClusterAddedMeanwhile(t *testing.T) {
	store, client := testStore()
	registry := Secret{Name: "registry", Clusters: []string{"x"}, Data: map[string]string{"password": "p"}}
	require.NoError(t, store.Create(t.Context(), "admin", registry))
	raced := false
	client.PrependReactor("update", "secrets", func(action clienttesting.Action) (bool, runtime.Object, error) {
		if raced {
			return false, nil, nil
		}
		raced = true
		registry.Clusters = []string{"x", "b"}
		meanwhile, err := Declaration("management", registry)
		require.NoError(t, err)
		require.NoError(t, client.Tracker().Update(action.GetResource(), meanwhile, "management"))
		return true, nil, apierrors.NewConflict(v1.Resource("secrets"), "js-registry-replication", nil)
	})
	require.NoError(t, store.Distribute(t.Context(), "registry", "a"))
	_, stored, err := store.Get(t.Context(), "registry")
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b", "x"}, stored.Clusters)
	assert.Equal(t, map[string]string{"password": "p"}, stored.Data)
}

func TestUpdateWithoutValuesNeedsReadableOnes(t *testing.T) {
	store, _ := testStore()
	_, err := store.Secrets.Create(t.Context(), &v1.Secret{ObjectMeta: metav1.ObjectMeta{Name: stationjobsecret.DeclarationName("broken")}}, metav1.CreateOptions{})
	require.NoError(t, err)
	err = store.Update(t.Context(), Secret{Name: "broken", Clusters: []string{"x"}})
	assert.Equal(t, refuse.New(http.StatusInternalServerError, "", "the stored secret cannot be read"), err)
	require.NoError(t, store.Update(t.Context(), Secret{Name: "broken", Clusters: []string{"x"}, Data: map[string]string{"key": "value"}}))
}
