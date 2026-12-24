package workflow

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// A join of a scanned Machine names it and gives it its admission, which the clear takes back. An administrator who
// withdrew that admission and gave the Machine another keeps the other one, although the join's claim is still there.
func TestClearingAScannedJoinTakesBackItsOwnAdmissionAlone(t *testing.T) {
	const scanned = `"address":"1.2.3.4","port":22,"hostKeyFingerprint":"SHA256:box","hostKeyAlgorithm":"ssh-ed25519"`
	for name, given := range map[string]string{"its own": "", "another": `{"spec":{"admit":{"type":"Robot"}}}`} {
		t.Run(name, func(t *testing.T) {
			s := newJoinScene(t, joinNetwork(nil, nil))
			s.precheck = "diskfree=1\n"
			machine, err := typedobject.Encode(&stationv1alpha1.Machine{
				TypeMeta:   metav1.TypeMeta{APIVersion: stationv1alpha1.GroupVersion.String(), Kind: "Machine"},
				ObjectMeta: metav1.ObjectMeta{Name: "candidate-1", Namespace: "station-system", UID: "machine-uid"},
				Spec:       stationv1alpha1.MachineSpec{Site: "office"},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.g.machines().Create(t.Context(), machine, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			patch := func(body string) {
				t.Helper()
				if _, err := s.g.machines().Patch(t.Context(), "candidate-1", types.MergePatchType, []byte(body), metav1.PatchOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			patch(`{"status":{"entry":{` + scanned + `}}}`)

			body := fmt.Sprintf(`{"cluster_id":"cluster-a","machine_name":"candidate-1","address":"1.2.3.4","user":"root","password":%q}`, joinPassword)
			if code, out := s.call(http.MethodPost, "/station/node-joins", body); code != http.StatusCreated {
				t.Fatalf("create = %d %v", code, out)
			}
			if j := s.wait(); j.Labels[stationv1alpha1.MachineLabel] != "candidate-1" || joinLoginOf(j).scanned != "candidate-1" {
				t.Fatalf("the join does not name its Machine: %v", j.Labels)
			}
			if claimed, err := s.g.readMachine(t.Context(), "candidate-1"); err != nil || claimed.Spec.Admit == nil || claimed.Spec.Admit.RequestedBy != "alice" {
				t.Fatalf("the Machine's admission: %+v, %v", claimed.Spec.Admit, err)
			}

			want := http.StatusOK
			if given != "" {
				patch(given)
				want = http.StatusBadGateway
			}
			if code, out := s.call(http.MethodPost, "/station/node-joins/cluster-a.box/clear", `{"machine_gone":true}`); code != want {
				t.Fatalf("clear = %d %v, want %d", code, out, want)
			}
			if left, err := s.g.readMachine(t.Context(), "candidate-1"); err != nil || (left.Spec.Admit != nil) != (given != "") {
				t.Fatalf("the admission after the clear: %+v, %v", left.Spec.Admit, err)
			}
		})
	}
}
