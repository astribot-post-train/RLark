package workflow

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func TestEarlierTunnelRequiresNativeNodeAbsence(t *testing.T) {
	const document = `{"publicKey":"original-key"}`
	for _, tc := range []struct {
		name, body, publicKey string
		status                int
		want                  bool
	}{
		{"detached", `{"kind":"Status","reason":"NotFound","details":{"kind":"nodes","name":"box"}}`, "original-key", 404, true},
		{"replacement node", `{"metadata":{"uid":"replacement"}}`, "original-key", 200, false},
		{"no tunnel key read from the machine", `{"kind":"Status","reason":"NotFound","details":{"kind":"nodes","name":"box"}}`, "", 404, false},
		{"proxy route missing", "404 page not found", "original-key", 404, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := &rlark.NodeJoin{ObjectMeta: metav1.ObjectMeta{Name: "cluster-a.box", UID: "new-attempt"},
				Spec:   rlark.NodeJoinSpec{ClusterID: "cluster-a", NodeName: "box"},
				Status: rlark.NodeJoinStatus{StagedRunStatus: rlark.StagedRunStatus{HostKey: "SHA256:verified"}, Facts: rlark.NodeJoinFacts{MachineFacts: rlark.MachineFacts{PublicKey: tc.publicKey}}}}
			box := &joinBox{answer: func(string) (string, error) { return inspectedHost("", document), nil }}
			g := &Service{hooks: Hooks{ProxyKubeRequest: func(_ context.Context, method, agent, path string, _ []byte) (*http.Response, error) {
				if method != http.MethodGet || path != "api/v1/nodes/box" || agent != "cluster-a" {
					t.Fatalf("unexpected native lookup %s %s %s", method, agent, path)
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			}}}
			proof, err := g.authorizeTakeover(t.Context(), box, j)
			if (err == nil) != tc.want {
				t.Fatalf("proof = %+v, %v", proof, err)
			}
		})
	}
}

func TestEarlierTunnelClaimRefusesChangedMarkerOrDocument(t *testing.T) {
	const oldDocument = `{"publicKey":"original-key"}`
	j := &rlark.NodeJoin{ObjectMeta: metav1.ObjectMeta{UID: "new-attempt"}}
	for _, tc := range []struct {
		marker, document string
		want             bool
	}{
		{"", oldDocument, true},
		{"previous-attempt", oldDocument, true},
		{"concurrent-owner", oldDocument, false},
		{"previous-attempt", `{"publicKey":"replacement-key"}`, false},
	} {
		t.Run(tc.marker+tc.document, func(t *testing.T) {
			h := newScriptHost(t)
			before := tc.marker
			if !tc.want {
				before = "previous-attempt"
			}
			if tc.marker != "" {
				h.write(joinTunnelHostMarker, tc.marker+"\n", 0600)
			}
			h.write("etc/rlark/station/bootstrap.json", tc.document+"\n", 0600)
			inspected := takeoverInspection{documentDigest: fmt.Sprintf("%x", sha256.Sum256([]byte(oldDocument+"\n")))}
			if before != "" {
				inspected.markerDigest = fmt.Sprintf("%x", sha256.Sum256([]byte(before+"\n")))
			}
			out, err := h.run(joinHostScript(j, "claim_takeover", inspected.variables()...))
			if (err == nil) != tc.want {
				t.Fatalf("claim expected %v: %s %v", tc.want, out, err)
			}
			got, _ := os.ReadFile(filepath.Join(h.root, joinTunnelHostMarker))
			if tc.want && string(got) != "new-attempt\n" || !tc.want && string(got) != tc.marker+"\n" {
				t.Fatalf("unexpected owner %q", got)
			}
		})
	}
}

// joinOfBox is the join, of UID uid, of the node box to cluster-a.
func joinOfBox(uid types.UID) *rlark.NodeJoin {
	return &rlark.NodeJoin{ObjectMeta: metav1.ObjectMeta{UID: uid}, Spec: rlark.NodeJoinSpec{ClusterID: "cluster-a", NodeName: "box"}}
}

// inspectedHost is what inspect_takeover prints of a host without a marker, with the worker, if any, and the tunnel document.
func inspectedHost(worker, document string) string {
	return fmt.Sprintf("%smarker_digest=\ndocument_digest=%x\n", worker, sha256.Sum256([]byte(document)))
}

// What inspect_takeover prints of a host is what claim_takeover finds there, also for a worker named by its join.yaml.
func TestAnInspectedHostIsTakenOver(t *testing.T) {
	h := newScriptHost(t)
	h.program("opt/rlark/bin/kubectl", `case "$*" in *certificate-authority-data*) printf Y2E= ;; *) printf https://member-api:6443 ;; esac`)
	h.program("opt/rlark/bin/kubeadm", "rm -f "+filepath.Join(h.root, "etc/kubernetes/kubelet.conf"))
	h.write("etc/kubernetes/kubelet.conf", "", 0600)
	h.write("var/lib/rlark/bootstrap/join.yaml", "nodeRegistration:\n  name: \"box\"\n", 0600)
	h.write("etc/rlark/station/bootstrap.json", "{}\n", 0600)
	host := joinOfBox("new-attempt")
	worker := fmt.Sprintf("box/%x/https://member-api:6443", sha256.Sum256([]byte("https://member-api:6443\nca")))
	out := h.must(joinHostScript(host, "inspect_takeover"))
	if want := inspectedHost("worker="+worker+"\n", "{}\n"); out != want {
		t.Fatalf("inspection %q, want %q", out, want)
	}
	inspected := takeoverInspection{documentDigest: provisioning.OutputValues(out)["document_digest"]}
	if out, err := h.run(joinHostScript(host, "claim_takeover", inspected.variables()...)); err == nil || !h.exists("etc/kubernetes/kubelet.conf") {
		t.Fatalf("claimed a host whose worker was not inspected: %s", out)
	}
	inspected.worker = worker
	h.must(joinHostScript(host, "clear_takeover", append(inspected.variables(), "may_reset_worker", "no")...))
	if h.exists("etc/kubernetes/kubelet.conf") || h.exists("etc/rlark/station/bootstrap.json") {
		t.Fatal("the worker or the tunnel document is still there")
	}
}

func TestResidualWorkerRequiresMatchingJoinIdentityAndResets(t *testing.T) {
	for _, test := range []struct {
		identity string
		want     bool
	}{
		{"", false}, {"another-cluster/box", false}, {"cluster-a/other", false}, {"cluster-a/box", true},
	} {
		t.Run(test.identity, func(t *testing.T) {
			h := newScriptHost(t)
			h.write("etc/kubernetes/kubelet.conf", "", 0600)
			if test.identity != "" {
				h.write(joinTunnelHostMarker+".identity", test.identity, 0600)
			}
			h.program("opt/rlark/bin/kubeadm", "rm -f "+filepath.Join(h.root, "etc/kubernetes/kubelet.conf"))
			out, err := h.run(joinHostScript(joinOfBox(""), "verify_worker_identity\nreset_worker"))
			if (err == nil) != test.want {
				t.Fatalf("allowed = %v, output %s", err, out)
			}
			if h.exists("etc/kubernetes/kubelet.conf") == test.want {
				t.Fatalf("credentials after %v: %s", err, out)
			}
		})
	}
}

// A reset that leaves the worker's credentials stops there: the tunnel stays, and so does the join's claim.
func TestAWorkerThatIsNotResetKeepsItsTunnel(t *testing.T) {
	h := newScriptHost(t)
	host := joinOfBox("join")
	h.program("var/lib/rlark/bootstrap/station-bootstrap", "exit 0")
	h.must(joinHostScript(host, "claim_tunnel"))
	h.write("etc/kubernetes/kubelet.conf", "", 0600)
	h.program("opt/rlark/bin/kubeadm", "exit 0")
	if out, err := h.run(joinHostScript(host, "clear_tunnel", "may_reset_worker", "yes")); err == nil || !h.exists("etc/rlark/station/bootstrap.json") {
		t.Fatalf("cleared the tunnel of a worker still there: %s", out)
	}
}

// kubeadm keeps a worker's runtime socket in the kubelet's configuration, which the installer reads: its lib-runtime.sh,
// or the lib.sh of an older one. Without an installer kubeadm finds the socket itself.
func TestAWorkerIsResetWithTheRuntimeItsKubeletHas(t *testing.T) {
	const fail, endpoint = "fail() { :; }\n", "runtime_endpoint() { echo /run/c.sock; }\n"
	const withSocket = "reset --force --cri-socket unix:///run/c.sock\n"
	for _, test := range []struct {
		installer map[string]string
		want      string
	}{
		{nil, "reset --force\n"},
		{map[string]string{"lib.sh": fail, "lib-runtime.sh": endpoint}, withSocket},
		{map[string]string{"lib.sh": fail + endpoint}, withSocket},
	} {
		h := newScriptHost(t)
		h.write("etc/kubernetes/kubelet.conf", "", 0600)
		h.write(joinTunnelHostMarker+".identity", "cluster-a/box", 0600)
		for name, text := range test.installer {
			h.write("var/lib/rlark/bootstrap/"+name, text, 0600)
		}
		h.program("opt/rlark/bin/kubeadm", `echo "$*"; rm -f `+filepath.Join(h.root, "etc/kubernetes/kubelet.conf"))
		if out := h.must(joinHostScript(joinOfBox(""), "reset_worker")); out != test.want {
			t.Fatalf("installer %v: kubeadm was given %q, want %q", test.installer, out, test.want)
		}
	}
}

func TestEarlierWorkerRequiresOriginalMemberAndNode(t *testing.T) {
	const server = "https://member-api:6443"
	const config = `{"metadata":{"name":"cluster-info","namespace":"kube-public"},"data":{"kubeconfig":"apiVersion: v1\nkind: Config\nclusters:\n- name: member\n  cluster:\n    server: https://member-api:6443\n    certificate-authority-data: Y2E=\n"}}`
	correct := fmt.Sprintf("box/%x/%s", sha256.Sum256([]byte(server+"\nca")), server)
	for _, test := range []struct {
		name, proof  string
		nativeStatus int
		want         bool
	}{
		{"original worker", correct, 404, true},
		{"same-name replacement", correct, 200, false},
		{"earlier cluster of the name", fmt.Sprintf("box/%x/%s", sha256.Sum256([]byte(server+"\nold-ca")), server), 404, true},
		{"another cluster", fmt.Sprintf("box/%x/https://replacement:6443", sha256.Sum256([]byte("https://replacement:6443\nca"))), 404, false},
		{"another node", "other/" + strings.SplitN(correct, "/", 2)[1], 404, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			j := &rlark.NodeJoin{ObjectMeta: metav1.ObjectMeta{UID: "new-attempt"}, Spec: rlark.NodeJoinSpec{ClusterID: "cluster-a", NodeName: "box"}, Status: rlark.NodeJoinStatus{StagedRunStatus: rlark.StagedRunStatus{HostKey: "SHA256:pinned"}, Facts: rlark.NodeJoinFacts{MachineFacts: rlark.MachineFacts{PublicKey: "original-key"}}}}
			box := &joinBox{answer: func(string) (string, error) {
				return inspectedHost("worker="+test.proof+"\n", `{"publicKey":"original-key"}`), nil
			}}
			g := &Service{hooks: Hooks{ProxyKubeRequest: func(_ context.Context, method, agent, path string, _ []byte) (*http.Response, error) {
				if method != http.MethodGet || agent != "cluster-a" {
					t.Fatalf("unexpected native request: %s %s", method, agent)
				}
				switch path {
				case "api/v1/namespaces/kube-public/configmaps/cluster-info":
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(config))}, nil
				case "api/v1/nodes/box":
					return &http.Response{StatusCode: test.nativeStatus, Body: io.NopCloser(strings.NewReader(`{"reason":"NotFound","details":{"kind":"nodes","name":"box"}}`))}, nil
				default:
					return nil, fmt.Errorf("unexpected node lookup %s", path)
				}
			}}}
			proof, err := g.authorizeTakeover(t.Context(), box, j)
			if (err == nil) != test.want || (test.want && proof.worker != test.proof) {
				t.Fatalf("proof = %+v, %v", proof, err)
			}
		})
	}
}

// A tunnel started on a machine that was a member before must not keep the earlier member's computed documents, whose
// address station-gateway would keep: both a taken-over tunnel and a retry of a claimed one start from the declared one.
func TestATunnelStartsFromTheDeclaredDocument(t *testing.T) {
	for _, function := range []string{"start_takeover", "claim_tunnel"} {
		h := newScriptHost(t)
		log := filepath.Join(h.root, "log")
		for _, name := range []string{"bin/systemctl", "bin/ip"} {
			h.program(name, `[ "$1" != show ] || echo inactive; echo "$(basename "$0") $*" >> `+log)
		}
		h.program("var/lib/rlark/bootstrap/station-bootstrap", "ls "+filepath.Join(h.root, "run/station-network")+" "+filepath.Join(h.root, "var/lib/station/wg")+" | grep json >> "+log+"\necho \"station-bootstrap $*\" >> "+log)
		for _, computed := range []string{"run/station-network/config.json", "var/lib/station/wg/last-applied.json"} {
			h.write(computed, "{}", 0600)
		}
		var inspected takeoverInspection
		if function == "start_takeover" {
			h.write("etc/rlark/station/bootstrap.json", "old", 0600)
			inspected = takeoverInspection{documentDigest: fmt.Sprintf("%x", sha256.Sum256([]byte("old")))}
		}
		h.must(joinHostScript(joinOfBox("new-attempt"), function, inspected.variables()...))
		ran, _ := os.ReadFile(log)
		want := "systemctl is-active -q rlark-station-gateway\nsystemctl stop rlark-station-gateway\nip link show st-wg0\nip link del st-wg0\nstation-bootstrap tunnel\n"
		if !strings.HasSuffix(string(ran), want) {
			t.Fatalf("%s ran %s", function, ran)
		}
		if document, _ := os.ReadFile(filepath.Join(h.root, "etc/rlark/station/bootstrap.json")); string(document) != "{}" {
			t.Fatalf("%s started from %q", function, document)
		}
	}
}
