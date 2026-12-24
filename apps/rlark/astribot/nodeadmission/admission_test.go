package nodeadmission

import (
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"

	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestJoinCodeTTLRejectsOverflow(t *testing.T) {
	// Multiplying this input first would wrap the duration to ten minutes.
	const wrapped = (1 << 55) + 600
	if _, err := JoinCodeTTL(wrapped); err == nil {
		t.Fatal("accepted a lifetime that fits only after integer overflow")
	}
	for seconds, want := range map[int64]time.Duration{0: 2 * time.Hour, 600: 10 * time.Minute, 604800: 7 * 24 * time.Hour} {
		ttl, err := JoinCodeTTL(seconds)
		if err != nil || ttl != want {
			t.Errorf("JoinCodeTTL(%d) = %v, %v, want %v", seconds, ttl, err, want)
		}
	}
}

type bootstrapStub struct{}

func (bootstrapStub) Address() string                                { return "192.0.2.1:8443" }
func (bootstrapStub) TunnelAddress() string                          { return "10.254.240.1:8443" }
func (bootstrapStub) Digest(context.Context, string) (string, error) { return "cadigest", nil }

// The line of a public code dials only the hubs at public endpoints, and is made only when one relays to Station API.
func TestPublicCommandOpensTheCodesTunnelToThePublicHubs(t *testing.T) {
	admission := func(relayed string) *v1alpha1.NodeAdmission {
		return &v1alpha1.NodeAdmission{
			TypeMeta:   metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "NodeAdmission"},
			ObjectMeta: metav1.ObjectMeta{Name: "away", Namespace: "agents"},
			Status: v1alpha1.NodeAdmissionStatus{JoinConfig: `{"address":"10.254.240.9/32","mtu":1380,"peers":[
				{"publicKey":"near","endpoint":"192.168.1.5:51821","allowedIPs":["10.0.0.0/8"],"keepaliveSeconds":25},
				{"publicKey":"hub","endpoint":"203.0.113.7:51821","allowedIPs":["10.254.240.5/32","` + relayed + `"],"keepaliveSeconds":25}]}`},
		}
	}
	command := func(admission *v1alpha1.NodeAdmission) (string, error) {
		stored, err := typedobject.Encode(admission)
		if err != nil {
			t.Fatal(err)
		}
		svc := Service{Client: dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), stored), Bootstrap: bootstrapStub{}}
		return svc.publicCommand(context.Background(), admission, joinCode{caDigest: "cadigest", code: "abcdefgh2345", privateKey: "secret"})
	}
	line, err := command(admission("10.254.240.0/24"))
	if err != nil {
		t.Fatal(err)
	}
	encoded := strings.TrimSuffix(strings.TrimPrefix(line, "echo "), " | base64 -d | sudo sh")
	script, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("%s: %v", line, err)
	}
	for _, want := range []string{
		"[Interface]\nPrivateKey = secret\n[Peer]\nPublicKey = hub\nEndpoint = 203.0.113.7:51821\nAllowedIPs = 10.254.240.5/32, 10.254.240.0/24\nPersistentKeepalive = 25\nRLARK_WG\n",
		"ip address add 10.254.240.9/32 dev rlark-join\nip link set rlark-join mtu 1380 up\n",
		"for prefix in 10.254.240.5/32 10.254.240.0/24; do",
		`echo "cadigest  $W/ca.crt"`, "https://10.254.240.1:8443/b/abcdefgh2345 -o $W/join.sh",
	} {
		if !strings.Contains(string(script), want) {
			t.Errorf("the script lacks %q:\n%s", want, script)
		}
	}
	if _, err := command(admission("10.254.241.0/24")); err == nil || !strings.Contains(err.Error(), "no hub with a public endpoint") {
		t.Fatalf("no public hub relays to Station API: %v", err)
	}
}
