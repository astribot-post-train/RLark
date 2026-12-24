package main

import (
	"log"
	"os"
	"reflect"

	"sigs.k8s.io/yaml"
)

// kubeletOverrides prints, as a kubeadm patch of the KubeletConfiguration,
// the settings in which this node's kubelet configuration differs from the
// cluster's. kubeadm writes the node's file anew from the cluster's on every
// upgrade; the patch carries what was set on this node only (swap handling on
// a workstation, CPU reservation on a robot) across it.
func kubeletOverrides(nodeFile, clusterFile string) {
	node, cluster := readYAML(nodeFile), readYAML(clusterFile)
	overrides := map[string]interface{}{}
	for key, value := range node {
		if key != "apiVersion" && key != "kind" && !reflect.DeepEqual(value, cluster[key]) {
			overrides[key] = value
		}
	}
	if len(overrides) == 0 {
		return
	}
	overrides["apiVersion"], overrides["kind"] = "kubelet.config.k8s.io/v1beta1", "KubeletConfiguration"
	os.Stdout.Write(toYAML(overrides))
}

func readYAML(path string) map[string]interface{} {
	data, err := os.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	var config map[string]interface{}
	if err := yaml.Unmarshal(data, &config); err != nil {
		log.Fatalf("%s: %v", path, err)
	}
	return config
}

func toYAML(value interface{}) []byte {
	out, err := yaml.Marshal(value)
	if err != nil {
		log.Fatal(err)
	}
	return out
}
