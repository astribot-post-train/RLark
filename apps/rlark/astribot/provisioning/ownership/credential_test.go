package ownership

import (
	"context"
	"errors"
	"testing"

	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

func TestStoreAgentCertCreateAndUpdate(t *testing.T) {
	ctx := context.Background()
	cl := fake.NewSimpleClientset()
	secrets := cl.CoreV1().Secrets("rlark-system")
	if err := StoreAgentCertificate(ctx, secrets, AgentCertificate("test", []byte("ca"), []byte("cert"), []byte("key"))); err != nil {
		t.Fatal(err)
	}
	s, err := secrets.Get(ctx, "rlark-agent-cert-test", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	s.Data["other"] = []byte("preserved")
	if _, err = secrets.Update(ctx, s, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	attempts := 0
	cl.PrependReactor("update", "secrets", func(a ktesting.Action) (bool, runtime.Object, error) {
		attempts++
		if attempts == 1 {
			return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: "secrets"}, "test", errors.New("conflict"))
		}
		return false, nil, nil
	})
	if err = StoreAgentCertificate(ctx, secrets, AgentCertificate("test", []byte("new-ca"), []byte("new-cert"), []byte("new-key"))); err != nil {
		t.Fatal(err)
	}
	s, err = secrets.Get(ctx, s.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if string(s.Data["tls.crt"]) != "new-cert" || string(s.Data["tls.key"]) != "new-key" || string(s.Data["other"]) != "preserved" || attempts != 2 {
		t.Fatalf("unexpected stored data or retries: %d", attempts)
	}
}

func TestStoreAgentCertRejectsForeignAndCreateFailure(t *testing.T) {
	ctx := context.Background()
	cl := fake.NewSimpleClientset()
	secrets := cl.CoreV1().Secrets("rlark-system")
	foreign := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "rlark-agent-cert-test", Labels: map[string]string{common.AgentCertLabelKey: common.AgentCertLabelValue}, Annotations: map[string]string{"rlark.io/cluster-id": "different"}}, Data: map[string][]byte{"tls.key": []byte("unchanged")}}
	if _, err := secrets.Create(ctx, foreign, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := StoreAgentCertificate(ctx, secrets, AgentCertificate("test", nil, nil, []byte("new"))); err == nil {
		t.Fatal("accepted foreign secret")
	}
	s, err := secrets.Get(ctx, foreign.Name, metav1.GetOptions{})
	if err != nil || string(s.Data["tls.key"]) != "unchanged" {
		t.Fatal("foreign secret changed", err)
	}
	denied := fake.NewSimpleClientset()
	denied.PrependReactor("create", "secrets", func(a ktesting.Action) (bool, runtime.Object, error) { return true, nil, errors.New("unavailable") })
	secrets = denied.CoreV1().Secrets("rlark-system")
	if err := StoreAgentCertificate(ctx, secrets, AgentCertificate("test", nil, nil, nil)); err == nil {
		t.Fatal("ignored create failure")
	}
	for _, a := range denied.Actions() {
		if a.GetVerb() == "update" {
			t.Fatal("updated after unrelated create error")
		}
	}
}
