package main

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"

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
	printYAML(overrides)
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

func printYAML(value interface{}) {
	out, err := yaml.Marshal(value)
	if err != nil {
		log.Fatal(err)
	}
	os.Stdout.Write(out)
}

func readCertificate(path string) *x509.Certificate {
	encoded, err := os.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	block, _ := pem.Decode(encoded)
	if block == nil {
		log.Fatalf("%s holds no certificate", path)
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		log.Fatalf("%s: %v", path, err)
	}
	return certificate
}

// controllerManagerArg prints the ClusterConfiguration of configFile with the
// controller manager given the argument, in the form of the configuration's
// version: a list of name and value in v1beta4, a map in v1beta3.
func controllerManagerArg(configFile, name, value string) {
	config := readYAML(configFile)
	manager, _ := config["controllerManager"].(map[string]interface{})
	if manager == nil {
		manager = map[string]interface{}{}
		config["controllerManager"] = manager
	}
	// v1beta3 serves a cluster whose kubeadm-config is still v1beta3: the robot
	// and cloud GPU clusters are on v1beta4, the office dev cluster is not verified.
	if config["apiVersion"] == "kubeadm.k8s.io/v1beta3" {
		arguments, _ := manager["extraArgs"].(map[string]interface{})
		if arguments == nil {
			arguments = map[string]interface{}{}
		}
		arguments[name] = value
		manager["extraArgs"] = arguments
	} else {
		arguments, _ := manager["extraArgs"].([]interface{})
		arguments = slices.DeleteFunc(arguments, func(argument interface{}) bool {
			held, _ := argument.(map[string]interface{})
			return held["name"] == name
		})
		manager["extraArgs"] = append(arguments, map[string]interface{}{"name": name, "value": value})
	}
	printYAML(config)
}

// certAddresses prints a line for every certificate under pki that names one
// of the addresses: a control plane that is to move with its machine holds
// none of the machine's own (control-plane.sh).
func certAddresses(pki string, addresses []string) {
	files, _ := filepath.Glob(filepath.Join(pki, "*.crt"))
	etcd, _ := filepath.Glob(filepath.Join(pki, "etcd", "*.crt"))
	for _, file := range append(files, etcd...) {
		for _, ip := range readCertificate(file).IPAddresses {
			for _, address := range addresses {
				if ip.Equal(net.ParseIP(address)) {
					fmt.Printf("the certificate %s names %s\n", file, address)
				}
			}
		}
	}
}
