package stationops

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestHoldArmsOnceAndCannotRenewAfterRelease(t *testing.T) {
	store := Holds{Records: fake.NewSimpleClientset().CoreV1().ConfigMaps("holds")}
	target := Request{Target: Target{ClusterID: "cluster", Name: "robot", NodeUID: "current"}, ID: "gesture"}
	at := time.Now()
	update := func(actor string, action holdAction, elapsed time.Duration) error {
		return store.Update(t.Context(), target, actor, action, at.Add(elapsed))
	}
	read := func() Hold {
		t.Helper()
		cm, err := store.Records.Get(t.Context(), commandName(Request{Target: target.Target})+"-hold", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		var record Hold
		if err := json.Unmarshal([]byte(cm.Data["hold"]), &record); err != nil {
			t.Fatal(err)
		}
		return record
	}
	if err := update("owner", "hold-begin", 0); err != nil || read().Armed {
		t.Fatalf("begin must only reserve, got %v", err)
	}
	if err := update("another", "hold-renew", time.Millisecond); !errors.Is(err, ErrConflict) {
		t.Fatalf("foreign renewal returned %v", err)
	}
	if err := update("owner", "hold-renew", time.Millisecond); err != nil || !read().Armed {
		t.Fatalf("renew did not arm the hold: %v", err)
	}
	if err := update("owner", "hold-release", 2*time.Millisecond); err != nil || read().Until != 0 || !read().Released {
		t.Fatalf("release did not publish a tombstone: %v", err)
	}
	if err := update("owner", "hold-renew", time.Millisecond); !errors.Is(err, ErrConflict) {
		t.Fatalf("delayed renewal returned %v", err)
	}
	if err := update("owner", "hold-begin", 4*time.Second); !errors.Is(err, ErrConflict) {
		t.Fatalf("same gesture restarted: %v", err)
	}
	target.ID = "next-gesture"
	if err := update("owner", "hold-begin", 5*time.Second); err != nil {
		t.Fatal(err)
	}
	first := target.ID
	target.ID = "other-gesture"
	if err := update("another", "hold-begin", 6*time.Second); err != errHoldLive {
		t.Fatalf("begin while another hold is live returned %v", err)
	}
	target.ID = first
	if err := update("owner", "hold-renew", 9*time.Second); err != errHoldEnded {
		t.Fatalf("lost heartbeats allowed an expired gesture to resume: %v", err)
	}
}

func TestHoldIsDeliverableOnlyWhileItsRobotMayAct(t *testing.T) {
	now := time.UnixMilli(1_000_000)
	at := func(elapsed time.Duration) int64 { return now.Add(elapsed).UnixMilli() }
	for name, test := range map[string]struct {
		hold Hold
		want bool
	}{
		"live":                 {Hold{Armed: true, Until: at(time.Second)}, true},
		"not armed":            {Hold{Until: at(time.Second)}, false},
		"ended":                {Hold{Armed: true, Until: at(0)}, false},
		"deadline too far off": {Hold{Armed: true, Until: at(holdTTL + time.Millisecond)}, false},
		"just released":        {Hold{Released: true, Revision: at(-time.Second)}, true},
		"released long ago":    {Hold{Released: true, Revision: at(-holdTTL - time.Millisecond)}, false},
		"released later":       {Hold{Released: true, Revision: at(2 * time.Second)}, false},
	} {
		if got := test.hold.deliverable(now); got != test.want {
			t.Errorf("%s: deliverable = %v", name, got)
		}
	}
}

func TestHoldRecordOfAnotherRobotIsNeitherReadNorReplaced(t *testing.T) {
	store := Holds{Records: fake.NewSimpleClientset().CoreV1().ConfigMaps("holds")}
	request := Request{Target: Target{ClusterID: "cluster", Name: "robot", NodeUID: "current"}, ID: "gesture"}
	if err := store.Update(t.Context(), request, "owner", holdBegin, time.Now()); err != nil {
		t.Fatal(err)
	}
	record, err := store.Records.Get(t.Context(), holdName(request.Target), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	record.Data["hold"] = strings.Replace(record.Data["hold"], `"current"`, `"replaced"`, 1)
	if _, err := store.Records.Update(t.Context(), record, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := store.Update(t.Context(), request, "owner", holdRenew, time.Now()); err != ErrConflict {
		t.Fatalf("renewal of another robot's record returned %v", err)
	}
}
