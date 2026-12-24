// Package controlplane is the management machine's containers as a release changes them: its docker compose project, and
// Station's API and controller, which the installer is laid down for.
package controlplane

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// ImageVariables is the variable of the control plane's env file that
// names each service's image (astribot/release/control-plane/rlark.compose.yaml).
var ImageVariables = map[string]string{
	"rlark-server":             "RLARK_SERVER_IMAGE",
	"rlark-controller-manager": "RLARK_CONTROLLER_MANAGER_IMAGE",
	"rlark-gateway":            "RLARK_GATEWAY_IMAGE",
	"rlark-ui":                 "RLARK_UI_IMAGE",
	"astribot-iam":             "ASTRIBOT_IAM_IMAGE",
	StationAPI:                 "STATION_API_IMAGE",
	StationController:          "STATION_CONTROLLER_IMAGE",
}

// ComposeFile is the control plane's compose file and its env file but the services' images.
type ComposeFile struct {
	File      string            `json:"file"`
	Variables map[string]string `json:"variables"`
}

// Compose is the control plane as docker compose runs it on the management
// machine. Its env file always says what each service runs: a service is
// started anew only after its line says the new image.
type Compose struct {
	Project, File, Env string
}

func (c Compose) Images(ctx context.Context) (map[string]string, error) {
	variables, err := c.env()
	if err != nil {
		return nil, err
	}
	images := map[string]string{}
	for service, variable := range ImageVariables {
		image, found, err := inspect(ctx, "{{.Config.Image}}", service)
		if err != nil {
			return nil, err
		}
		if !found {
			image = variables[variable]
		}
		if image != "" {
			images[service] = image
		}
	}
	return images, nil
}

func (c Compose) Configs(ctx context.Context) (map[string]string, error) {
	hashes := map[string]string{}
	for service := range ImageVariables {
		out, found, err := inspect(ctx, `{{.State.Running}} {{index .Config.Labels "com.docker.compose.config-hash"}}`, service)
		if err != nil {
			return nil, err
		}
		running, hash, _ := strings.Cut(out, " ")
		if found && running == "true" {
			hashes[service] = hash
		}
	}
	return hashes, nil
}

// env is the env file's variables, the services' images among them.
func (c Compose) env() (map[string]string, error) {
	data, err := os.ReadFile(c.Env)
	if err != nil {
		return nil, err
	}
	variables := map[string]string{}
	for line := range strings.Lines(string(data)) {
		if key, value, found := strings.Cut(strings.TrimSpace(line), "="); found && !strings.HasPrefix(key, "#") {
			variables[key] = value
		}
	}
	return variables, nil
}

func (c Compose) Compose(context.Context) (*ComposeFile, error) {
	file, err := os.ReadFile(c.File)
	if err != nil {
		return nil, err
	}
	variables, err := c.env()
	if err != nil {
		return nil, err
	}
	for _, image := range ImageVariables {
		delete(variables, image)
	}
	return &ComposeFile{File: string(file), Variables: variables}, nil
}

// Hashes writes compose and images where the compose file is not, and reads every service's hash of them.
func (c Compose) Hashes(ctx context.Context, compose ComposeFile, images map[string]string) (map[string]string, error) {
	dir, err := os.MkdirTemp("", "rlark-compose-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	file, env := filepath.Join(dir, "compose.yaml"), filepath.Join(dir, "env")
	if err := os.WriteFile(file, []byte(compose.File), 0o600); err != nil {
		return nil, err
	}
	variables := maps.Clone(compose.Variables)
	for service, variable := range ImageVariables {
		variables[variable] = images[service]
	}
	if err := os.WriteFile(env, envFile(variables), 0o600); err != nil {
		return nil, err
	}
	out, err := docker(ctx, "compose", "-p", c.Project, "-f", file, "--env-file", env, "config", "--hash", "*")
	if err != nil {
		return nil, fmt.Errorf("docker compose config --hash: %w", err)
	}
	hashes := map[string]string{}
	for line := range strings.Lines(out) {
		if service, hash, found := strings.Cut(strings.TrimSpace(line), " "); found {
			hashes[service] = hash
		}
	}
	return hashes, nil
}

func (c Compose) Write(_ context.Context, compose ComposeFile) error {
	env, err := c.env()
	if err != nil {
		return err
	}
	variables := maps.Clone(compose.Variables)
	for _, image := range ImageVariables {
		if value, set := env[image]; set {
			variables[image] = value
		}
	}
	if err := replaceFile(c.File, []byte(compose.File), 0o644); err != nil {
		return err
	}
	return replaceFile(c.Env, envFile(variables), 0o600)
}

// envFile is an env file of variables, one a line, sorted.
func envFile(variables map[string]string) []byte {
	var out strings.Builder
	for _, key := range slices.Sorted(maps.Keys(variables)) {
		fmt.Fprintf(&out, "%s=%s\n", key, variables[key])
	}
	return []byte(out.String())
}

// replaceFile writes a file whole: whoever reads it reads the old one or the new one.
func replaceFile(path string, data []byte, mode os.FileMode) error {
	next := path + ".next"
	if err := os.WriteFile(next, data, mode); err != nil {
		return err
	}
	return os.Rename(next, path)
}

func (c Compose) Pull(ctx context.Context, image string) error {
	if _, err := docker(ctx, "pull", "--quiet", image); err != nil {
		return fmt.Errorf("docker pull %s: %w", image, err)
	}
	return nil
}

func (c Compose) Set(ctx context.Context, service, image string) error {
	variables, err := c.env()
	if err != nil {
		return err
	}
	services, err := c.docker(ctx, "config", "--services")
	if err != nil {
		return fmt.Errorf("docker compose config --services: %w", err)
	}
	if !slices.Contains(strings.Fields(services), service) {
		if err := c.removeOrphan(ctx, service); err != nil {
			return err
		}
		// Images reads the line of a service without a container.
		delete(variables, ImageVariables[service])
		return replaceFile(c.Env, envFile(variables), 0o600)
	}
	variables[ImageVariables[service]] = image
	if err := replaceFile(c.Env, envFile(variables), 0o600); err != nil {
		return err
	}
	if _, err := c.docker(ctx, "up", "-d", "--quiet-pull", "--no-deps", service); err != nil {
		return fmt.Errorf("docker compose up %s: %w", service, err)
	}
	return c.restartDependents(ctx, service)
}

// restartDependents restarts the services that depend on service: each holds the address of the container it replaced
// (the console's nginx resolves rlark-gateway once, at its start), and compose does not restart them for an up of the
// dependency alone.
func (c Compose) restartDependents(ctx context.Context, service string) error {
	rendered, err := c.docker(ctx, "config", "--format", "json")
	if err != nil {
		return fmt.Errorf("docker compose config: %w", err)
	}
	var config struct {
		Services map[string]struct {
			DependsOn map[string]any `json:"depends_on"`
		} `json:"services"`
	}
	if err := json.Unmarshal([]byte(rendered), &config); err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(config.Services)) {
		if _, depends := config.Services[name].DependsOn[service]; !depends {
			continue
		}
		if _, err := c.docker(ctx, "restart", name); err != nil {
			return fmt.Errorf("docker compose restart %s: %w", name, err)
		}
	}
	return nil
}

func (c Compose) removeOrphan(ctx context.Context, service string) error {
	format := `{{index .Config.Labels "com.docker.compose.project"}} {{index .Config.Labels "com.docker.compose.service"}}`
	got, found, err := inspect(ctx, format, service)
	if err != nil || !found {
		return err
	}
	if want := c.Project + " " + service; got != want {
		return fmt.Errorf("refuse to remove container %s: compose ownership is %q, want %q", service, got, want)
	}
	if _, err := docker(ctx, "rm", "-f", service); err != nil {
		return fmt.Errorf("docker rm orphan %s: %w", service, err)
	}
	return nil
}

// docker runs a docker compose command on the machine's own project.
func (c Compose) docker(ctx context.Context, args ...string) (string, error) {
	return docker(ctx, slices.Concat([]string{"compose", "-p", c.Project, "-f", c.File, "--env-file", c.Env}, args)...)
}

// inspect is what format reads of the container service, trimmed; found is false when there is no such container.
func inspect(ctx context.Context, format, service string) (string, bool, error) {
	out, err := docker(ctx, "inspect", "--format", format, service)
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "no such object") {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("docker inspect %s: %w", service, err)
	}
	return strings.TrimSpace(out), true, nil
}

// docker is what a docker command prints; one that fails says why with what it wrote to stderr.
func docker(ctx context.Context, args ...string) (string, error) {
	var stderr strings.Builder
	command := exec.CommandContext(ctx, "docker", args...)
	command.Stderr = &stderr
	out, err := command.Output()
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}
