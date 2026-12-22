package stationmember

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

func TestDaemonSetReadySaysTheDaemonSetIsMissing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := fake.NewSimpleClientset()
		// A real client returns an empty object beside the error, not nil.
		client.PrependReactor("get", "daemonsets", func(ktesting.Action) (bool, runtime.Object, error) {
			return true, &appsv1.DaemonSet{}, apierrors.NewNotFound(appsv1.Resource("daemonsets"), "agent")
		})
		member := &Member{Client: client}
		_, err := member.DaemonSetReady(t.Context(), "station-system", "agent", time.Minute)
		if want := "DaemonSet station-system/agent is not there after 1m0s"; err == nil || err.Error() != want {
			t.Fatalf("got %v, want %s", err, want)
		}
		refused := errors.New("refused")
		client.PrependReactor("get", "daemonsets", func(ktesting.Action) (bool, runtime.Object, error) { return true, nil, refused })
		if _, err := member.DaemonSetReady(t.Context(), "station-system", "agent", time.Minute); !errors.Is(err, refused) {
			t.Fatalf("got %v, want the API's error", err)
		}
	})
}
