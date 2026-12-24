package controlplane

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDockersOwnErrorIsReported(t *testing.T) {
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "docker"), []byte("#!/bin/sh\necho 'permission denied on the daemon socket' >&2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", directory+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, err := (Compose{}).Configs(t.Context()); err == nil || !strings.Contains(err.Error(), "permission denied on the daemon socket") {
		t.Errorf("%v", err)
	}
}

// A service that is stopped or has no container still has an image, which the state before a run records, and no
// running definition, so that a run starts it.
func TestComposeReadsTheImageOfAServiceThatDoesNotRun(t *testing.T) {
	directory := t.TempDir()
	script := `#!/bin/sh
case "$3 $4" in
  *State.Running*rlark-gateway) echo 'false hash' ;;
  *State.Running*rlark-ui) echo 'true hash' ;;
  *rlark-gateway) echo stopped-image ;;
  *rlark-ui) echo running-image ;;
  *) echo 'Error: No such object' >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(directory, "docker"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", directory+string(os.PathListSeparator)+os.Getenv("PATH"))
	compose := Compose{Env: filepath.Join(directory, "env")}
	if err := os.WriteFile(compose.Env, []byte("RLARK_GATEWAY_IMAGE=next-image\nRLARK_SERVER_IMAGE=env-image\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	images, err := compose.Images(t.Context())
	if want := map[string]string{"rlark-gateway": "stopped-image", "rlark-ui": "running-image", "rlark-server": "env-image"}; err != nil || !maps.Equal(images, want) {
		t.Errorf("images %v, %v", images, err)
	}
	configs, err := compose.Configs(t.Context())
	if want := map[string]string{"rlark-ui": "hash"}; err != nil || !maps.Equal(configs, want) {
		t.Errorf("configs %v, %v", configs, err)
	}
}

func TestComposeSetRemovesOnlyOwnedOrphans(t *testing.T) {
	directory := t.TempDir()
	composeFile := filepath.Join(directory, "compose.yaml")
	envFile := filepath.Join(directory, "env")
	if err := os.WriteFile(composeFile, []byte("services:\n  rlark-ui: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(envFile, []byte("ASTRIBOT_IAM_IMAGE=iam\nR=/tmp/rlark\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	docker := filepath.Join(directory, "docker")
	logFile := filepath.Join(directory, "docker.log")
	script := `#!/bin/sh
printf '%s\n' "$*" >> "$FAKE_DOCKER_LOG"
case "$1" in
  compose) printf 'rlark-ui\n' ;;
  inspect) printf '%s astribot-iam\n' "$FAKE_DOCKER_PROJECT" ;;
  rm) exit 0 ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(docker, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", directory+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_DOCKER_LOG", logFile)
	compose := Compose{Project: "rlark", File: composeFile, Env: envFile}

	t.Setenv("FAKE_DOCKER_PROJECT", "rlark")
	if err := compose.Set(context.Background(), "astribot-iam", "unused-image"); err != nil {
		t.Fatalf("remove owned orphan: %v", err)
	}
	log, err := os.ReadFile(logFile)
	if err != nil || !strings.Contains(string(log), "rm -f astribot-iam") {
		t.Fatalf("owned orphan was not removed, docker log %q, err %v", log, err)
	}
	if env, err := os.ReadFile(envFile); err != nil || string(env) != "R=/tmp/rlark\n" {
		t.Fatalf("the removed service's image is still in the env file: %q, %v", env, err)
	}

	if err := os.WriteFile(logFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_DOCKER_PROJECT", "another-project")
	if err := compose.Set(context.Background(), "astribot-iam", "unused-image"); err == nil || !strings.Contains(err.Error(), "refuse to remove container") {
		t.Fatalf("foreign container removal error = %v", err)
	}
	log, err = os.ReadFile(logFile)
	if err != nil || strings.Contains(string(log), "rm -f astribot-iam") {
		t.Fatalf("foreign container removal was attempted, docker log %q, err %v", log, err)
	}
}

// A service is started with its image in the env file, then the services that depend on it are restarted, and no other.
func TestComposeSetStartsTheServiceAndRestartsItsDependents(t *testing.T) {
	directory := t.TempDir()
	script := `#!/bin/sh
printf '%s\n' "${*##*--env-file "$FAKE_ENV" }" >> "$FAKE_DOCKER_LOG"
case "$*" in
  *"config --services") echo rlark-gateway ;;
  *"config --format json") echo '{"services":{"rlark-gateway":{},"rlark-ui":{"depends_on":{"rlark-gateway":{}}},"station-api":{}}}' ;;
esac
`
	if err := os.WriteFile(filepath.Join(directory, "docker"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	compose := Compose{Project: "rlark", File: filepath.Join(directory, "compose.yaml"), Env: filepath.Join(directory, "env")}
	logFile := filepath.Join(directory, "docker.log")
	t.Setenv("PATH", directory+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_DOCKER_LOG", logFile)
	t.Setenv("FAKE_ENV", compose.Env)
	if err := os.WriteFile(compose.Env, []byte("R=/tmp/rlark\nRLARK_GATEWAY_IMAGE=old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := compose.Set(t.Context(), "rlark-gateway", "new"); err != nil {
		t.Fatal(err)
	}
	if env, want := mustReadFile(t, compose.Env), "R=/tmp/rlark\nRLARK_GATEWAY_IMAGE=new\n"; env != want {
		t.Errorf("the env file: %q", env)
	}
	want := "config --services\nup -d --quiet-pull --no-deps rlark-gateway\nconfig --format json\nrestart rlark-ui\n"
	if log := mustReadFile(t, logFile); log != want {
		t.Errorf("docker compose ran %q", log)
	}
}

func mustReadFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
