package hardware

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rlinf/rlark/apps/rlark/pkg/addons"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/yaml"
)

func TestHardwarePackages(t *testing.T) {
	for _, name := range []string{"hardware-exporter", "hardware-prometheus"} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{}
			for _, path := range []string{"addon.yaml", "manifests/workload.yaml"} {
				b, err := os.ReadFile(filepath.Join("../../../../astribot/addons/catalog", name, path))
				if err != nil {
					t.Fatal(err)
				}
				files[filepath.Base(path)] = string(b)
			}
			item, err := addons.FromPackage(files)
			if err != nil {
				t.Fatal(err)
			}
			values := map[string]string{"targets": "s1u-047:m1:r1;s1u-090:m2:r2", "server": "server008"}
			rendered, err := item.Render(values, "rlark-system", name, "test")
			if err != nil {
				t.Fatal(err)
			}
			kinds := map[string]int{}
			for _, manifest := range rendered {
				d := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(manifest.Raw), 4096)
				for {
					var obj unstructured.Unstructured
					err := d.Decode(&obj)
					if errors.Is(err, io.EOF) {
						break
					}
					if err != nil {
						t.Fatal(err)
					}
					if obj.Object == nil {
						continue
					}
					if obj.GetNamespace() != "rlark-system" {
						t.Fatal(obj.GetName())
					}
					kinds[obj.GetKind()]++
					switch obj.GetKind() {
					case "Service":
						if _, ok, _ := unstructured.NestedString(obj.Object, "spec", "type"); ok {
							t.Fatal("must use ClusterIP default")
						}
					case "DaemonSet", "StatefulSet":
						spec, ok, _ := unstructured.NestedMap(obj.Object, "spec", "template", "spec")
						if !ok || spec["automountServiceAccountToken"] != false || spec["hostNetwork"] != nil || spec["hostPID"] != nil {
							t.Fatal("unsafe pod")
						}
						if obj.GetKind() == "DaemonSet" && !strings.Contains(string(manifest.Raw), "--collector.thermal_zone") {
							t.Fatal("missing CPU thermal zones")
						}
						if !strings.Contains(string(manifest.Raw), "registry.rlark.internal:5443/rlark/monitoring/") || !strings.Contains(string(manifest.Raw), "@sha256:") {
							t.Fatal("image not pinned")
						}
					case "ConfigMap":
						cfg, _, _ := unstructured.NestedString(obj.Object, "data", "prometheus.yml")
						if !strings.Contains(cfg, "source_labels: [__name__,mode,type]") || !strings.Contains(cfg, "node_thermal_zone_temp;;x86_pkg_temp") || !strings.Contains(cfg, "node_cpu_seconds_total;idle;") {
							t.Fatal("unexpected thermal or CPU allowlist")
						}
						if !strings.Contains(cfg, "hw-s1u-047.") || !strings.Contains(cfg, "hw-s1u-090.") || !strings.Contains(cfg, "management_uid: \"r2\"") {
							t.Fatal(cfg)
						}
					default:
						t.Fatal(obj.GetKind())
					}
				}
			}
			if name == "hardware-exporter" && (kinds["DaemonSet"] != 2 || kinds["Service"] != 2) {
				t.Fatal(kinds)
			}
			if name == "hardware-prometheus" && (kinds["StatefulSet"] != 1 || kinds["Service"] != 1 || kinds["ConfigMap"] != 1) {
				t.Fatal(kinds)
			}
			values["targets"] = "missing"
			if _, err := item.Render(values, "rlark-system", name, "test"); err == nil {
				t.Fatal("accepted malformed target")
			}
		})
	}
}
