package clusterupgrade

import (
	"errors"
	"strings"
	"testing"
)

const digest = "sha256:1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef"

const imagesConfig = `apiVersion: rlark.io/v1alpha1
kind: DeployConfig
plane: data
kubernetes:
  agent-image: registry.example/agent@` + digest + `
  image: registry.example/tools@` + digest + "\n"

func TestParseImagePlan(t *testing.T) {
	want := ImagePlan{Target: Images{"registry.example/agent@" + digest, "registry.example/tools@" + digest}}
	if got, err := ParseImagePlan(imagesConfig, ClusterOnlyMode); err != nil || got != want {
		t.Fatalf("parse = %+v, %v", got, err)
	}
	for _, input := range []string{
		imagesConfig + "  replicas: 3\n",
		imagesConfig + "  agent-image: registry.example/other@" + digest + "\n",
		imagesConfig + "---\nplane: data\n",
		strings.Replace(imagesConfig, "@"+digest, ":latest", 1),
	} {
		if _, err := ParseImagePlan(input, ClusterOnlyMode); err == nil {
			t.Fatalf("accepted invalid configuration: %s", input)
		}
	}
	if _, err := ParseImagePlan(imagesConfig, ManagedNodeMode); err == nil {
		t.Fatal("a managed node Agent upgrade accepted a missing node image")
	}
	managed := imagesConfig + "  node-agent-image: registry.example/node@" + digest + "\n"
	want.NodeImage = "registry.example/node@" + digest
	if got, err := ParseImagePlan(managed, ManagedNodeMode); err != nil || got != want {
		t.Fatalf("managed parse = %+v, %v", got, err)
	}
	for name, input := range map[string]string{
		"kubernetes.image-pull-secrets": imagesConfig + "  image-pull-secrets: [secret]\n",
		"kubernetes.node-agent-image":   managed,
		"storage":                       imagesConfig + "storage: {}\n",
		"kubernetes.replicas":           imagesConfig + "  <<: {replicas: 3}\n",
		"plugins":                       imagesConfig + "plugins: ~\n",
	} {
		_, err := ParseImagePlan(input, ClusterOnlyMode)
		var field *FieldError
		if !errors.As(err, &field) || field.Field != name {
			t.Fatalf("unexpected rejected field instead of %s: %v", name, err)
		}
	}
	for _, input := range []string{
		imagesConfig + "  \"a secret\": 1\n",
		imagesConfig + "plane: data\n",
		imagesConfig + "  1: value\n",
		strings.Replace(imagesConfig, "kubernetes:", "kubernetes: &images", 1) + "  <<: *images\n",
	} {
		var field *FieldError
		if _, err := ParseImagePlan(input, ClusterOnlyMode); err == nil || errors.As(err, &field) || strings.Contains(err.Error(), "secret") {
			t.Fatalf("a malformed field was accepted or repeated: %v", err)
		}
	}
}

func TestPublicMessageFiltersUnstructuredTerminationOutput(t *testing.T) {
	if got := PublicMessage(`{"kind":"unsupported-field", "field":"kubernetes.image-pull-secrets"}`); got != "unsupported DeployConfig field kubernetes.image-pull-secrets" {
		t.Fatalf("message = %q", got)
	}
	for _, input := range []string{"Bearer credential", `{"kind":"unknown","field":"secret"}`, `{"kind":"unsupported-field","field":"token with whitespace"}`} {
		if got := PublicMessage(input); got != "" {
			t.Fatalf("exposed arbitrary termination output %q", got)
		}
	}
}

func TestFinalResultIsPublishedByAllItsCauses(t *testing.T) {
	for kind, err := range map[string]error{
		"rollback-conflict": errors.Join(ErrRollbackFailed, ErrTargetChanged),
		"rollout-failed":    errors.Join(ErrRolledBack, errors.New("timeout")),
		"execution-failed":  errors.Join(ErrRollbackFailed, errors.New("timeout")),
	} {
		if got := diagnose(err); got != (Diagnostic{Kind: kind}) {
			t.Errorf("%v is published as %+v", err, got)
		}
	}
}
