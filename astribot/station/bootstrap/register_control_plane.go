package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
)

// controlPlaneHandover is what RLark installs its part of the new cluster with: the administrator's credential, the CA
// of the registry this installer trusts and the machine's GPUs.
func controlPlaneHandover(code, publicKey string) ([]byte, error) {
	kubeconfig, err := os.ReadFile("/etc/kubernetes/admin.conf")
	if err != nil {
		return nil, err
	}
	registryCAs, err := filepath.Glob(stage + "/certs.d/*/ca.crt")
	if err != nil || len(registryCAs) != 1 {
		return nil, fmt.Errorf("the installer trusts %d registries, not one", len(registryCAs))
	}
	registryCA, err := os.ReadFile(registryCAs[0])
	if err != nil {
		return nil, err
	}
	// A machine with no NVIDIA driver has no GPUs to name.
	gpus, _ := exec.Command("nvidia-smi", "--query-gpu=name", "--format=csv,noheader").Output()
	return json.Marshal(nodeapi.ControlPlaneHandover{
		Code: code, PublicKey: publicKey, Kubeconfig: string(kubeconfig), RegistryCA: string(registryCA), GPUs: string(gpus),
	})
}

// registerControlPlane hands the new cluster over to RLark. The tunnel has just changed to the machine's own key, so
// Station API may take a while to answer through it.
func registerControlPlane(client *http.Client, server, code, publicKey string) error {
	body, err := controlPlaneHandover(code, publicKey)
	if err != nil {
		return err
	}
	for began := time.Now(); ; time.Sleep(5 * time.Second) {
		response, err := client.Post(server+"/v1/bootstrap/control-plane", "application/json", bytes.NewReader(body))
		if err == nil {
			answer, _ := io.ReadAll(io.LimitReader(response.Body, 1<<10))
			response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return nil
			}
			err = fmt.Errorf("Station API answers %s: %s", response.Status, bytes.TrimSpace(answer))
			// 404 and 409 stand, and each counts as a wrong code there, which holds up other machines' joins.
			if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusConflict {
				return fmt.Errorf("the control plane is made, but RLark does not take it over: %w", err)
			}
		}
		if time.Since(began) > 5*time.Minute {
			return fmt.Errorf("the control plane is made, but it could not be handed over to RLark (%v): run the line again", err)
		}
	}
}
