package addons

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/yaml"
)

// An item of the catalog directory is offered and rendered like a built-in
// one, in both layouts, and appears without a restart.
func TestCatalogDirectoryAddsItemsAtRuntime(t *testing.T) {
	dir := t.TempDir()
	r := newCatalog(dir)
	builtIn := len(r.List())
	write := func(name, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	meta := "name: %s\ndisplayName: Robot\ncategory: robot\nversion: v1\ndescription: d\nparameters:\n- {name: image, displayName: Image, type: string, required: true}\n"
	manifest := "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: profile, namespace: {{ .Namespace }}}\ndata: {image: \"{{ .Values.image }}\"}\n"
	write("fleet-robot-s1u/addon.yaml", strings.Replace(meta, "%s", "fleet-robot-s1u", 1))
	write("fleet-robot-s1u/manifests/profile.yaml", manifest)
	// The shape of a mounted ConfigMap: manifests beside addon.yaml, revisions in "..data".
	write("flat/addon.yaml", strings.Replace(meta, "%s", "flat-item", 1))
	write("flat/profile.yaml", manifest)
	write("flat/..data/ignored.yaml", "not: a manifest")
	// A built-in name: other content for the built-in version is refused, another version is one more item.
	builtInRclone, _ := r.Get("csi-driver-rclone")
	write("clash/addon.yaml", strings.Replace(strings.Replace(meta, "%s", "csi-driver-rclone", 1), "version: v1", "version: "+builtInRclone.Meta().Version, 1))
	write("rclone-before/addon.yaml", strings.Replace(strings.Replace(meta, "%s", "csi-driver-rclone", 1), "version: v1", "version: v0.0.9", 1))
	write("rclone-before/profile.yaml", manifest)
	write("fleet-robot-s1u-next/addon.yaml", strings.Replace(strings.Replace(meta, "%s", "fleet-robot-s1u", 1), "version: v1", "version: v1.10.0", 1))
	write("fleet-robot-s1u-between/addon.yaml", strings.Replace(strings.Replace(meta, "%s", "fleet-robot-s1u", 1), "version: v1", "version: v1.9.0", 1))

	r.readAt = time.Time{} // the directory was read while it was empty; let it be read again
	if got := len(r.List()); got != builtIn+5 {
		t.Fatalf("catalog has %d items, want %d built-in and 5 from the directory", got, builtIn)
	}
	for _, name := range []string{"fleet-robot-s1u", "flat-item"} {
		addon, ok := r.GetVersion(name, "v1")
		if !ok {
			t.Fatalf("%s is not offered", name)
		}
		rendered, err := addon.Render(map[string]string{"image": "registry/robot@sha256:1"}, "rlark-system", name, "uid")
		if err != nil || len(rendered) != 1 || !strings.Contains(string(rendered[0].Raw), "registry/robot@sha256:1") || !strings.Contains(string(rendered[0].Raw), "namespace: rlark-system") {
			t.Fatalf("%s rendered %v %v", name, rendered, err)
		}
	}
	if addon, _ := r.Get("csi-driver-rclone"); addon != builtInRclone {
		t.Fatal("a directory item replaced a built-in one")
	}
	if addon, _ := r.GetVersion("csi-driver-rclone", builtInRclone.Meta().Version); addon != builtInRclone {
		t.Fatal("the directory's content replaced the built-in version's")
	}
	if addon, ok := r.GetVersion("csi-driver-rclone", "v0.0.9"); !ok || len(PackageOf(addon).Files) != 2 {
		t.Fatal("a further version of a built-in item is not offered")
	}
	// The current version of a name that is not built in is its highest, as numbers.
	if addon, _ := r.Get("fleet-robot-s1u"); addon.Meta().Version != "v1.10.0" {
		t.Fatalf("current version %s, want v1.10.0", addon.Meta().Version)
	}
	if _, ok := r.GetVersion("fleet-robot-s1u", "v2"); ok {
		t.Fatal("a version the catalog does not hold was offered")
	}

	// A later item appears once the directory is read again.
	write("later/addon.yaml", strings.Replace(meta, "%s", "later-item", 1))
	r.readAt = time.Time{}
	if _, ok := r.Get("later-item"); !ok {
		t.Fatal("an item added to the directory is not offered")
	}
}

// An item of the directory is offered with the text it shares from beside its addon.yaml, whole in its Package, and is
// not offered without it: the build's own text may be another version's.
func TestCatalogDirectoryItemBringsItsSharedText(t *testing.T) {
	dir := t.TempDir()
	item := filepath.Join(dir, "relay")
	os.MkdirAll(filepath.Join(item, "manifests"), 0o755)
	os.WriteFile(filepath.Join(item, "addon.yaml"), []byte("name: relay\nversion: v1\n"), 0o644)
	os.WriteFile(filepath.Join(item, "manifests", "c.yaml"), []byte("data:\n  volume.sh: |\n    @shared node-volume.sh\n  a: b\n"), 0o644)
	r := newCatalog(dir)
	if _, ok := r.Get("relay"); ok || !strings.Contains(r.problem, "node-volume.sh") {
		t.Fatalf("offered without its shared text: %q", r.problem)
	}
	os.WriteFile(filepath.Join(item, "node-volume.sh"), []byte("set -eu\necho made\n"), 0o644)
	r.readAt = time.Time{}
	relay, ok := r.Get("relay")
	if !ok {
		t.Fatalf("not offered: %s", r.problem)
	}
	if got := PackageOf(relay).Files["c.yaml"]; got != "data:\n  volume.sh: |\n    set -eu\n    echo made\n  a: b\n" {
		t.Fatalf("packaged as %q", got)
	}
	// Shared text may itself share text, at the sum of both indentations; what that lacks is a problem as well.
	os.WriteFile(filepath.Join(item, "node-volume.sh"), []byte("make() {\n  @shared steps.sh\n}\n"), 0o644)
	r.readAt = time.Time{}
	if _, ok := r.Get("relay"); ok || !strings.Contains(r.problem, "steps.sh") {
		t.Fatalf("offered without the text its shared text shares: %q", r.problem)
	}
	os.WriteFile(filepath.Join(item, "steps.sh"), []byte("one\ntwo\n"), 0o644)
	r.readAt = time.Time{}
	if relay, ok = r.Get("relay"); !ok {
		t.Fatalf("not offered: %s", r.problem)
	}
	if got := PackageOf(relay).Files["c.yaml"]; got != "data:\n  volume.sh: |\n    make() {\n      one\n      two\n    }\n  a: b\n" {
		t.Fatalf("packaged as %q", got)
	}
}

// A Package holds what an item is rendered from, and renders the same after it was published and read back.
func TestPackageRendersLikeItsItem(t *testing.T) {
	for _, meta := range Catalog.List() {
		item, _ := Catalog.Get(meta.Name)
		pkg := PackageOf(item)
		published := pkg.ConfigMap("cluster-a")
		if published.Name != PackageName(meta.Name, meta.Version) || !*published.Immutable || published.Labels[LabelPackage] != meta.Name {
			t.Fatalf("published as %#v", published.ObjectMeta)
		}
		size := 0
		for _, content := range published.Data {
			size += len(content)
		}
		if size > 900_000 {
			t.Fatalf("%s is %d bytes, more than a ConfigMap holds", meta.Name, size)
		}
		read, err := FromPackage(published.Data)
		if err != nil {
			t.Fatal(err)
		}
		values := map[string]string{}
		for _, parameter := range meta.Parameters {
			if parameter.Required && parameter.Default == "" {
				values[parameter.Name] = "registry.example/image@sha256:1"
			}
		}
		want, wantErr := item.Render(values, "rlark-system", meta.Name, "uid")
		got, gotErr := read.Render(values, "rlark-system", meta.Name, "uid")
		if wantErr != nil || gotErr != nil || len(want) != len(got) {
			t.Fatalf("%s: rendered %d (%v) from the catalog and %d (%v) from the package", meta.Name, len(want), wantErr, len(got), gotErr)
		}
		decodeStrict(t, meta.Name, want)
		for i := range want {
			if string(want[i].Raw) != string(got[i].Raw) {
				t.Fatalf("%s: manifest %d differs", meta.Name, i)
			}
		}
	}
	if PackageName("s1u-robot", "V1.1.0+build 2") != "addon-package-s1u-robot-v1.1.0-build-2" {
		t.Fatal(PackageName("s1u-robot", "V1.1.0+build 2"))
	}
	if _, err := FromPackage(map[string]string{"daemonset.yaml": "kind: DaemonSet"}); err == nil {
		t.Fatal("a package without addon.yaml was accepted")
	}
}

func TestMissingRequired(t *testing.T) {
	meta, err := parseMeta([]byte(`parameters:
- {name: image, required: true}
- {name: mode, required: true, default: auto}
- {name: note}
- {name: device}
- {name: url, requiredWith: device}
`))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		values map[string]string
		want   string
	}{
		{map[string]string{"image": "i"}, ""},
		{map[string]string{}, "image"},
		{map[string]string{"image": "i", "mode": ""}, "mode"},
		{map[string]string{"image": "i", "device": "d"}, "url"},
		{map[string]string{"image": "i", "device": "d", "url": "u"}, ""},
	} {
		if got := strings.Join(MissingRequired(meta, test.values), ","); got != test.want {
			t.Fatalf("%v: missing %q, want %q", test.values, got, test.want)
		}
	}
}

var (
	strictDecoder = serializer.NewCodecFactory(clientgoscheme.Scheme, serializer.EnableStrict).UniversalDeserializer()
	separator     = regexp.MustCompile(`(?m)^---\s*$`)
	comment       = regexp.MustCompile(`(?m)^\s*#.*$`)
)

// decodeStrict decodes every document rendered as a Kubernetes object, refusing unknown and duplicate fields.
func decodeStrict(t *testing.T, name string, manifests []Manifest) []runtime.Object {
	t.Helper()
	var objects []runtime.Object
	for _, manifest := range manifests {
		for _, document := range separator.Split(string(manifest.Raw), -1) {
			if strings.TrimSpace(comment.ReplaceAllString(document, "")) == "" {
				continue
			}
			object, _, err := strictDecoder.Decode([]byte(document), nil, nil)
			if err != nil {
				t.Fatalf("%s: %v\n%s", name, err, document)
			}
			objects = append(objects, object)
		}
	}
	return objects
}

func render(t *testing.T, name string, values map[string]string) []runtime.Object {
	t.Helper()
	item, _ := Catalog.Get(name)
	manifests, err := item.Render(values, "rlark-system", name, "uid")
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return decodeStrict(t, name, manifests)
}

func containerNames(containers []corev1.Container) []string {
	var names []string
	for _, container := range containers {
		names = append(names, container.Name)
	}
	return names
}

// patchedAnnotations are those of the Node's patch an init container left in dir (annotate-node.yaml sends it).
func patchedAnnotations(t *testing.T, dir string) map[string]string {
	t.Helper()
	raw, _ := os.ReadFile(filepath.Join(dir, "node.yaml"))
	var patch metav1.PartialObjectMetadata
	if err := yaml.UnmarshalStrict(raw, &patch); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	return patch.Annotations
}

// The live robots' s1u-robot: the device layer, its Station and the Orin payloads, each payload an init container of
// its own.
func TestS1URobotRendersTheDeviceLayerAndEachPayload(t *testing.T) {
	values := map[string]string{
		"image": "registry/rlark/s1u-robot@sha256:1", "deviceImage": "registry/fleet/robot@sha256:2",
		"orinPayloads":      "quest-bridge=registry/fleet/quest-bridge@sha256:3,leds=registry/x/leds@sha256:4",
		"stationControlURL": "http://fleet-dashboard.rlark.internal:33334",
		"rollCall":          `{"nod": {"part": "astribot_head", "axis": 1}}`,
	}
	item, _ := Catalog.Get("s1u-robot")
	missing := MissingRequired(item.Meta(), map[string]string{"image": values["image"], "deviceImage": values["deviceImage"]})
	if !slices.Equal(missing, []string{"stationControlURL"}) {
		t.Fatalf("a device layer without its Station's control URL: missing %v", missing)
	}
	var daemonSet *appsv1.DaemonSet
	for _, object := range render(t, "s1u-robot", values) {
		if d, ok := object.(*appsv1.DaemonSet); ok {
			daemonSet = d
		}
	}
	pod := daemonSet.Spec.Template.Spec
	if got := containerNames(pod.InitContainers); !slices.Equal(got, []string{"device-data", "payload-0", "payload-1"}) {
		t.Fatalf("init containers %v", got)
	}
	names := containerNames(pod.Containers)
	// The roll call's gestures reach the node tuner as they were given, JSON and all.
	tuner := pod.Containers[slices.Index(names, "tuner")]
	if roll := tuner.Env[slices.IndexFunc(tuner.Env, func(e corev1.EnvVar) bool { return e.Name == "S1U_ROLL_CALL" })]; roll.Value != values["rollCall"] {
		t.Fatalf("roll call %q", roll.Value)
	}
	if !slices.Contains(names, "device") || slices.Contains(names, "device-video") || !slices.Contains(names, "station") {
		t.Fatalf("containers %v", names)
	}
	// The Station: the device layer's image, its control URL, a memory limit of its own, its own /dev/shm in memory,
	// the claim's directory read-only and the in-use marks writable; the Pod gives it a minute to leave.
	station := pod.Containers[slices.Index(names, "station")]
	mounts := map[string]bool{}
	for _, mount := range station.VolumeMounts {
		mounts[mount.Name+":"+mount.MountPath] = mount.ReadOnly
	}
	volume := pod.Volumes[slices.IndexFunc(pod.Volumes, func(v corev1.Volume) bool { return v.Name == "station-shm" })]
	if station.Image != values["deviceImage"] || !slices.Equal(station.Command, []string{"/device/start", "--station"}) ||
		station.Env[0].Name != "STATION_CONTROL_URL" || station.Env[0].Value != values["stationControlURL"] ||
		station.Resources.Limits.Memory().String() != "4Gi" || station.Resources.Requests.Memory().String() != "2Gi" ||
		volume.EmptyDir.Medium != corev1.StorageMediumMemory || volume.EmptyDir.SizeLimit.String() != "512Mi" ||
		!maps.Equal(mounts, map[string]bool{"device-data:/var/lib/fleet": false, "device-run:/run/fleet": false,
			"device-token:/site-token": true, "station-shm:/dev/shm": false, "profile:/etc/rlark/s1u": true,
			"host:/run/rlark/s1u": true, "in-use:/run/rlark/in-use": false}) || *pod.TerminationGracePeriodSeconds < 60 {
		t.Fatalf("station %+v, volume %+v, grace %d", station, volume, *pod.TerminationGracePeriodSeconds)
	}
	// The episode outbox: the device layer's image, on its own beside the Station, with no capability and nothing
	// of the host writable but the data directory.
	episodes := pod.Containers[slices.Index(names, "episodes")]
	mounts = map[string]bool{}
	for _, mount := range episodes.VolumeMounts {
		mounts[mount.Name+":"+mount.MountPath] = mount.ReadOnly
	}
	if episodes.Image != values["deviceImage"] || !slices.Equal(episodes.Command, []string{"/device/start", "--episodes"}) ||
		len(episodes.SecurityContext.Capabilities.Add) != 0 || episodes.Resources.Limits.Memory().IsZero() ||
		!maps.Equal(mounts, map[string]bool{"device-data:/var/lib/fleet": false, "device-token:/site-token": true,
			"profile:/etc/rlark/s1u": true, "host:/run/rlark/s1u": true}) {
		t.Fatalf("episodes %+v", episodes)
	}
	// The cameras: served on the node's port the Gateway reaches through the Pod's proxy, ready once it answers; it
	// and the orin container share the directory a USB reset is asked through, and of the host's it reads only whether
	// the robot is in use (a stuck camera's driver is restarted only while it is not).
	video, orin := pod.Containers[slices.Index(names, "video")], pod.Containers[slices.Index(names, "orin")]
	shared := func(c corev1.Container) bool {
		return slices.ContainsFunc(c.VolumeMounts, func(m corev1.VolumeMount) bool { return m.Name == "camera" && m.MountPath == "/camera" })
	}
	inUse := slices.ContainsFunc(video.VolumeMounts, func(m corev1.VolumeMount) bool {
		return m.Name == "in-use" && m.MountPath == "/in-use" && m.ReadOnly
	})
	if video.ReadinessProbe.HTTPGet.Path != "/cameras" || video.ReadinessProbe.HTTPGet.Port.IntValue() != 18891 ||
		len(video.VolumeMounts) != 2 || !shared(video) || !inUse || !shared(orin) || !strings.HasSuffix(video.Command[2], "/s1u/device/cameras.py") {
		t.Fatalf("video %+v", video)
	}
	// Their H.264: beside the keeper, not in it, so that an encoder out of memory ends only itself.
	h264 := pod.Containers[slices.Index(names, "h264")]
	if h264.Image != values["image"] || !slices.Equal(h264.Command, []string{"python3", "/s1u/device/camera_h264.py"}) ||
		h264.ReadinessProbe.TCPSocket.Port.IntValue() != 18892 || len(h264.SecurityContext.Capabilities.Add) != 0 ||
		h264.Resources.Limits.Memory().String() != "384Mi" || h264.Resources.Limits.Cpu().String() != "2" || len(h264.VolumeMounts) != 0 {
		t.Fatalf("h264 %+v", h264)
	}
	// The Pod fits what the node profile leaves the Pods, with 256 MiB for the cluster's own Pods: its requests
	// kubelet's allocatable (S1U_KUBERNETES_MEMORY_MIB less the eviction threshold; a Pod that does not fit is never
	// placed, and the robot is left without its power, tuner and device layer), its limits kubepods.slice's
	// memory.max (S1U_KUBERNETES_MEMORY_MIB; past it the kernel ends an arbitrary container of this node-critical
	// Pod, not the one that ran away).
	profile, _ := os.ReadFile("../../../../astribot/s1u/tuner/node_profile.env")
	mib := func(key string) int64 {
		value, _ := strconv.ParseInt(regexp.MustCompile(`(?m)^` + key + `=(\d+)$`).FindStringSubmatch(string(profile))[1], 10, 64)
		return value << 20
	}
	var requested, limited int64
	for _, container := range pod.Containers {
		requested += container.Resources.Requests.Memory().Value()
		limited += container.Resources.Limits.Memory().Value()
	}
	if room := mib("S1U_KUBERNETES_MEMORY_MIB") - mib("S1U_EVICTION_MEMORY_MIB") - 256<<20; requested > room {
		t.Fatalf("the Pod requests %d MiB of memory, the node profile leaves it %d MiB", requested>>20, room>>20)
	}
	if room := mib("S1U_KUBERNETES_MEMORY_MIB") - 256<<20; limited > room {
		t.Fatalf("the Pod's memory limits are %d MiB, the node profile leaves it %d MiB", limited>>20, room>>20)
	}
}

// fleet-episode-relay: one Pod on the site's node, on its network, over a node volume the Addon makes, with the site
// token as the file Fleet reads and ready by its /health.
func TestFleetEpisodeRelayRenders(t *testing.T) {
	item, _ := Catalog.Get("fleet-episode-relay")
	values := map[string]string{"image": "registry/fleet/robot@sha256:2", "nodeSelector": "kubernetes.io/hostname=cache", "volumeSize": "60G"}
	if missing := MissingRequired(item.Meta(), map[string]string{"image": values["image"]}); !slices.Equal(missing, []string{"volumeSize"}) {
		t.Fatalf("a relay without its volume's size: missing %v", missing)
	}
	var deployment *appsv1.Deployment
	for _, object := range render(t, "fleet-episode-relay", values) {
		if d, ok := object.(*appsv1.Deployment); ok {
			deployment = d
		}
	}
	pod := deployment.Spec.Template.Spec
	relay, volume := pod.Containers[0], pod.InitContainers[0]
	if !pod.HostNetwork || pod.NodeSelector["kubernetes.io/hostname"] != "cache" || len(pod.ImagePullSecrets) != 0 ||
		!slices.Equal(volume.Args[2:], []string{"60G", "/var/lib/rlark/fleet-episode-relay"}) ||
		!slices.Equal(relay.Command, []string{"/opt/fleet/bin/python", "-m", "fleet.workers.relay_service", "--config", "configs/workers/site_relay.yaml"}) ||
		relay.ReadinessProbe.HTTPGet.Path != "/health" || relay.ReadinessProbe.HTTPGet.Port.IntValue() != 8030 ||
		relay.Env[0].Value != "/var/lib/fleet/site_token" || relay.VolumeMounts[1].MountPath != relay.Env[0].Value || relay.VolumeMounts[1].SubPath != "site_token" ||
		relay.VolumeMounts[0].MountPath != "/var/lib/fleet/relay" || pod.Volumes[0].HostPath.Path != "/var/lib/rlark/fleet-episode-relay" || pod.Volumes[1].Secret.SecretName != "fleet-site-token" {
		t.Fatalf("relay %+v", pod)
	}
}

// rdma-device-plugin: the NICs of the PCI device ids alone in the plugin's config, and Pods replaced when it changes.
func TestRDMADevicePluginRendersItsConfig(t *testing.T) {
	var config, annotation string
	var pod corev1.PodSpec
	for _, object := range render(t, "rdma-device-plugin", map[string]string{"devicePluginImage": "registry/mirror/rdma@sha256:1", "deviceIDs": "1021,101d"}) {
		switch o := object.(type) {
		case *corev1.ConfigMap:
			config = o.Data["config.json"]
		case *appsv1.DaemonSet:
			annotation, pod = o.Spec.Template.Annotations["rlark.io/config"], o.Spec.Template.Spec
		}
	}
	var parsed struct {
		ConfigList []struct {
			ResourcePrefix, ResourceName string
			RdmaHcaMax                   int
			Selectors                    struct{ Vendors, DeviceIDs []string }
		}
	}
	if err := json.Unmarshal([]byte(config), &parsed); err != nil {
		t.Fatalf("%v: %s", err, config)
	}
	hca := parsed.ConfigList[0]
	if hca.ResourcePrefix != "rdma" || hca.ResourceName != "hca" || hca.RdmaHcaMax != 64 ||
		!slices.Equal(hca.Selectors.Vendors, []string{"15b3"}) || !slices.Equal(hca.Selectors.DeviceIDs, []string{"1021", "101d"}) {
		t.Fatalf("config %s", config)
	}
	if annotation != config || !pod.HostNetwork || pod.NodeSelector["rlark.io/accelerator"] != "nvidia" || pod.Containers[0].SecurityContext != nil || len(pod.Containers) != 1 {
		t.Fatalf("annotation %q, pod %+v", annotation, pod)
	}
	// Nodes whose network forgets idle RoCE sessions keep them up.
	for _, object := range render(t, "rdma-device-plugin", map[string]string{"devicePluginImage": "registry/mirror/rdma@sha256:1", "peers": "192.168.32.2 192.168.32.3"}) {
		if o, ok := object.(*appsv1.DaemonSet); ok {
			pod = o.Spec.Template.Spec
		}
	}
	if len(pod.Containers) != 2 || pod.Containers[1].Env[0].Value != "192.168.32.2 192.168.32.3" || *pod.Containers[1].SecurityContext.RunAsUser != 65534 {
		t.Fatalf("pod %+v", pod)
	}
}

// registry-trust on stubbed nodes: a config_path that is a list becomes its first directory and the runtime restarts
// once; it does not on a node that has one directory already, nor where the runtime is the installer's, as on robots. The
// runtime is the one of the kubelet's config file or, on a node of an older kubeadm, of its flag.
func TestRegistryTrustRestartsOnlyARuntimeWithAListOfDirectories(t *testing.T) {
	const list, single = "/etc/containerd/certs.d:/etc/docker/certs.d", "/etc/containerd/certs.d"
	var script string
	values := map[string]string{"hosts": "a.internal:5443,b:1", "mirrors": "http://127.0.0.1:5444", "caCert": "CA", "image": "busybox", "kubectlImage": "kubectl"}
	for _, object := range render(t, "registry-trust", values) {
		if object, ok := object.(*appsv1.DaemonSet); ok {
			script = object.Spec.Template.Spec.InitContainers[0].Command[2]
		}
	}
	for _, test := range []struct {
		runtime, kubeletFile, setting, path, wantPath string
		restarts                                      int
	}{
		{"containerd", "config.yaml", "containerRuntimeEndpoint: \"%s\"\n", list, single, 1},
		{"containerd-robot", "kubeadm-flags.env", "KUBELET_KUBEADM_ARGS=\"--container-runtime-endpoint=%s --v=2\"\n", list, single, 1},
		{"containerd", "config.yaml", "containerRuntimeEndpoint: \"%s\"\n", single, single, 0},
		{"containerd-fleet", "config.yaml", "containerRuntimeEndpoint: \"%s\"\n", list, list, 0},
	} {
		dir := t.TempDir()
		os.MkdirAll(filepath.Join(dir, "host/etc", test.runtime), 0o755)
		os.MkdirAll(filepath.Join(dir, "host/var/lib/kubelet"), 0o755)
		os.WriteFile(filepath.Join(dir, "host/var/lib/kubelet", test.kubeletFile), []byte(fmt.Sprintf(test.setting, "unix:///run/"+test.runtime+"/containerd.sock")), 0o644)
		config := filepath.Join(dir, "host/etc", test.runtime, "config.toml")
		os.WriteFile(config, []byte("config_path = '"+test.path+"'\nuse_local_image_pull = false\n"), 0o644)
		os.WriteFile(filepath.Join(dir, "nsenter"), []byte("#!/bin/sh\necho \"$*\" >> "+dir+"/asked\n"), 0o755)
		stubbed := strings.NewReplacer("/host/", dir+"/host/", "/host$", dir+"/host$", "/shared/", dir+"/").Replace(script)
		command := exec.Command("sh", "-ec", stubbed)
		command.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "HOSTS="+values["hosts"], "MIRRORS="+values["mirrors"], "CA_CERT=CA")
		if out, err := command.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v %s", test, err, out)
		}
		notes := patchedAnnotations(t, dir)
		asked, _ := os.ReadFile(filepath.Join(dir, "asked"))
		left, _ := os.ReadFile(config)
		if strings.Count(string(asked), "systemctl restart "+test.runtime+"\n") != test.restarts || !strings.Contains(string(left), "'"+test.wantPath+"'") ||
			len(notes["rlark.io/registry-trust.spec"]) != 16 || notes["rlark.io/registry-trust.state"] != "applied "+notes["rlark.io/registry-trust.spec"] ||
			(notes["rlark.io/registry-trust-containerd"] != "") != (test.restarts == 1) {
			t.Fatalf("%v: asked %q, config %q, annotations %v", test, asked, left, notes)
		}
		hosts, _ := os.ReadFile(filepath.Join(dir, "host/etc/containerd/certs.d/b:1/hosts.toml"))
		if want := "server = \"https://b:1\"\n\n[host.\"http://127.0.0.1:5444\"]\n  capabilities = [\"pull\", \"resolve\"]\n\n[host.\"https://b:1\"]\n  capabilities = [\"pull\", \"resolve\"]\n  ca = \"ca.crt\"\n"; string(hosts) != want {
			t.Fatalf("hosts.toml %q", hosts)
		}
	}
}

// site-registry in the roles the site runs: the registry on a local volume beside its loopback entry, and the
// pull-through cache with its prewarm.
func TestSiteRegistryRendersTheSitesRoles(t *testing.T) {
	base := map[string]string{"image": "registry@sha256:x", "relayImage": "rlark@sha256:y", "listen": "0.0.0.0:5443"}
	for _, test := range []struct {
		values      map[string]string
		deployments int
		containers  int
	}{
		{map[string]string{"storage": "filesystem", "volumeSize": "300G", "localListen": "127.0.0.1:5443"}, 1, 2},
		{map[string]string{"role": "cache", "upstream": "https://origin.rlark.internal:5443", "caCert": "-----BEGIN CERTIFICATE-----\nx\n-----END CERTIFICATE-----", "prewarm": "registry.rlark.internal:5443/fleet/robot@sha256:z"}, 2, 2},
	} {
		values := maps.Clone(base)
		maps.Copy(values, test.values)
		var deployments []*appsv1.Deployment
		for _, object := range render(t, "site-registry", values) {
			if d, ok := object.(*appsv1.Deployment); ok {
				deployments = append(deployments, d)
			}
		}
		if len(deployments) != test.deployments || len(deployments[len(deployments)-1].Spec.Template.Spec.Containers) != test.containers {
			t.Fatalf("%v: %d Deployments", test.values, len(deployments))
		}
	}
}

// node-ingress-shaping: one Pod on each chosen node, in the node's network and PIDs, with the rates the site gave, and
// a script the shell accepts.
func TestNodeIngressShapingRenders(t *testing.T) {
	item, _ := Catalog.Get("node-ingress-shaping")
	if missing := MissingRequired(item.Meta(), map[string]string{"image": "registry/rlark/busybox@sha256:1"}); !slices.Equal(missing, []string{"ingressRate"}) {
		t.Fatalf("shaping without a rate: missing %v", missing)
	}
	values := map[string]string{"image": "registry/rlark/busybox@sha256:1", "ingressRate": "184mbit",
		"nodeSelector": "kubernetes.io/hostname=gpu-1", "exempt": "192.168.0.0/16"}
	var daemonSet *appsv1.DaemonSet
	for _, object := range render(t, "node-ingress-shaping", values) {
		daemonSet = object.(*appsv1.DaemonSet)
	}
	pod := daemonSet.Spec.Template.Spec
	shape := pod.Containers[0]
	env := map[string]string{}
	for _, variable := range shape.Env {
		env[variable.Name] = variable.Value
	}
	if !pod.HostNetwork || !pod.HostPID || pod.NodeSelector["kubernetes.io/hostname"] != "gpu-1" || !*shape.SecurityContext.Privileged ||
		!maps.Equal(env, map[string]string{"INGRESS_RATE": "184mbit", "EGRESS_RATE": "", "INTERFACE": "", "ISOLATION": "triple-isolate", "EXEMPT": "192.168.0.0/16"}) ||
		!slices.Equal(shape.ReadinessProbe.Exec.Command, []string{"test", "-f", "/tmp/ready"}) {
		t.Fatalf("shaping %+v", pod)
	}
	if out, err := exec.Command("sh", "-n", "-c", shape.Args[0]).CombinedOutput(); err != nil {
		t.Fatalf("the script: %v %s", err, out)
	}
}

// node-kernel: one Pod on each chosen node, in the node's network and PIDs, with the site's modules and sysctls, and a
// script the shell accepts.
func TestNodeKernelRenders(t *testing.T) {
	values := map[string]string{"image": "registry/rlark/busybox@sha256:1", "nodeSelector": "kubernetes.io/hostname=server008",
		"modules": "tcp_bbr", "sysctls": "net.ipv4.tcp_congestion_control=bbr;net.ipv4.tcp_allowed_congestion_control=reno cubic bbr"}
	var daemonSet *appsv1.DaemonSet
	for _, object := range render(t, "node-kernel", values) {
		daemonSet = object.(*appsv1.DaemonSet)
	}
	pod := daemonSet.Spec.Template.Spec
	kernel := pod.Containers[0]
	env := map[string]string{}
	for _, variable := range kernel.Env {
		env[variable.Name] = variable.Value
	}
	if !pod.HostNetwork || !pod.HostPID || pod.NodeSelector["kubernetes.io/hostname"] != "server008" || !*kernel.SecurityContext.Privileged ||
		!maps.Equal(env, map[string]string{"MODULES": values["modules"], "SYSCTLS": values["sysctls"]}) {
		t.Fatalf("node-kernel %+v", pod)
	}
	// Ended while the node is up it removes its files; while the node shuts down they stay for the next boot.
	dir := t.TempDir()
	asked := filepath.Join(dir, "asked")
	os.WriteFile(filepath.Join(dir, "nsenter"), []byte("#!/bin/sh\necho \"$*\" >> "+asked+"\ncase \"$*\" in *systemctl*) echo \"$NODE_STATE\";; esac\n"), 0o755)
	script := strings.Replace(kernel.Args[0], "keep 60 hold", "kill -TERM $$", 1)
	for state, removed := range map[string]bool{"running": true, "degraded": true, "stopping": false, "offline": false, "": false} {
		os.Remove(asked)
		command := exec.Command("sh", "-c", script)
		command.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "NODE_STATE="+state)
		if out, err := command.CombinedOutput(); err != nil {
			t.Fatalf("%q: %v %s", state, err, out)
		}
		if calls, _ := os.ReadFile(asked); strings.Contains(string(calls), "rm -f /etc/modules-load.d/rlark-node-kernel.conf /etc/sysctl.d/91-rlark-node-kernel.conf") != removed {
			t.Fatalf("%q: %s", state, calls)
		}
	}
}

// One round of what node-kernel and node-ingress-shaping keep on a stubbed node: a Pod that is not ready yet, at its start
// or after a round that failed, always sets it; a ready one only where it was changed.
func TestNodeScriptsSetWhatDoesNotHold(t *testing.T) {
	addons := map[string]struct{ round, set, changed, failed string }{
		"node-kernel":          {"hold", "modules: m; sysctls: a=1", "a value was changed on the node", "not set, tried again in 60 s"},
		"node-ingress-shaping": {"dev='' told=false; keep_shaped", "eth0: ingress at 1mbit", "the shaping was removed or changed", "eth0: shaping failed, tried again in 10 s"},
	}
	for name, addon := range addons {
		values := map[string]string{"image": "busybox", "ingressRate": "1mbit", "interface": "eth0", "modules": "m", "sysctls": "a=1"}
		script := render(t, name, values)[0].(*appsv1.DaemonSet).Spec.Template.Spec.Containers[0].Args[0]
		for _, test := range []struct {
			ready, held, settable bool
			said                  []string
		}{
			{false, true, true, []string{addon.set}},
			{false, false, false, []string{addon.failed}},
			{true, true, true, nil},
			{true, false, false, []string{addon.changed, addon.failed}},
		} {
			dir := t.TempDir()
			if test.ready {
				os.WriteFile(filepath.Join(dir, "ready"), nil, 0o644)
			}
			// What the node answers when it is asked for its state, and whether it takes a change.
			os.WriteFile(filepath.Join(dir, "nsenter"), []byte(`#!/bin/sh
case "$*" in
*"sysctl -n"*) $HELD && echo 1; exit 0 ;;
*show*) $HELD && echo "<A,UP> qdisc cake 1: Redirect to device ifb-ingress"; exit 0 ;;
esac
$SETTABLE`), 0o755)
			round := strings.ReplaceAll(script[:strings.Index(script, "\ntrap ")], "/tmp/", dir+"/") + "\n" + addon.round
			command := exec.Command("sh", "-c", round)
			command.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "MODULES=m", "SYSCTLS=a=1", "INTERFACE=eth0", "INGRESS_RATE=1mbit",
				"EXEMPT=", "EGRESS_RATE=", "ISOLATION=flows", "HELD="+strconv.FormatBool(test.held), "SETTABLE="+strconv.FormatBool(test.settable))
			out, err := command.CombinedOutput()
			missing := slices.ContainsFunc(test.said, func(line string) bool { return !strings.Contains(string(out), line) })
			if (err == nil) != test.settable || missing || strings.Count(string(out), "\n") != len(test.said) {
				t.Fatalf("%s %+v: %v %s", name, test, err, out)
			}
		}
	}
}

// node-ssh-keys: one Pod on each node but the robots and container nodes, people's keys mounted from the job secret, the node's own keys
// annotated by kubectl, an SSH service on the Node's address where sshd is install, and scripts the shell accepts.
func TestNodeSSHKeysRenders(t *testing.T) {
	values := map[string]string{"image": "registry/rlark/busybox@sha256:1", "kubectlImage": "registry/kubectl@sha256:2", "accounts": "server baidu", "sshd": "install"}
	var daemonSet *appsv1.DaemonSet
	for _, object := range render(t, "node-ssh-keys", values) {
		if object, ok := object.(*appsv1.DaemonSet); ok {
			daemonSet = object
		}
	}
	pod := daemonSet.Spec.Template.Spec
	terms := pod.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms[0].MatchExpressions
	if !pod.HostPID || pod.HostNetwork || terms[0].Key != "rlark.io/node-category" || terms[0].Operator != corev1.NodeSelectorOpNotIn ||
		terms[1].Key != "rlark.io/container-node" || terms[1].Operator != corev1.NodeSelectorOpDoesNotExist ||
		pod.Volumes[0].Secret.SecretName != "robot-ssh-keys" || pod.InitContainers[1].Image != values["kubectlImage"] ||
		pod.Containers[0].Env[0].Value != "server baidu" || pod.Containers[0].Env[1].Value != "install" ||
		pod.InitContainers[0].Env[1].Value != "install" || pod.InitContainers[0].Env[2].ValueFrom.FieldRef.FieldPath != "status.hostIP" {
		t.Fatalf("node-ssh-keys %+v", pod)
	}
	read := pod.InitContainers[0].Args[0]
	sshd := read[strings.Index(read, "sh -ec '")+len("sh -ec '") : strings.Index(read, "' - \"$NODE_ADDRESS\"")]
	for _, script := range []string{read, sshd, pod.Containers[0].Args[0]} {
		if out, err := exec.Command("sh", "-n", "-c", script).CombinedOutput(); err != nil {
			t.Fatalf("a script: %v %s", err, out)
		}
	}
}

// place() rewrites a person's authorized_keys on the encoding machines: run it once against a stubbed node (nsenter
// passes through, getent knows only "server") and check it keeps the account's own lines and follows the page.
func TestNodeSSHKeysPlaces(t *testing.T) {
	values := map[string]string{"image": "busybox", "kubectlImage": "kubectl", "accounts": "server baidu"}
	var script string
	for _, object := range render(t, "node-ssh-keys", values) {
		if object, ok := object.(*appsv1.DaemonSet); ok {
			script = object.Spec.Template.Spec.Containers[0].Args[0]
		}
	}
	dir := t.TempDir()
	home, page, bin := filepath.Join(dir, "home"), filepath.Join(dir, "page"), filepath.Join(dir, "bin")
	stubs := map[string]string{
		"nsenter": "while [ \"$1\" != -- ]; do shift; done; shift; exec \"$@\"",
		"getent":  "[ \"$2\" = server ] && echo \"server:x:1000:1000::" + home + ":/bin/sh\"",
		"id":      "echo server",
		"install": "for last; do :; done; mkdir -p \"$last\"",
		"chown":   "true",
	}
	os.MkdirAll(bin, 0o755)
	for name, body := range stubs {
		os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755)
	}
	script = strings.ReplaceAll(script[:strings.Index(script, "\nkeep ")], "/ssh-keys/authorized_keys", page) + "\nplace\n"
	os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
	file := filepath.Join(home, ".ssh", "authorized_keys")
	os.WriteFile(file, []byte("ssh-ed25519 OWN me@laptop\nssh-ed25519 OLD rlark-operator:gone\n"), 0o644)
	for _, step := range []struct{ page, want string }{
		{"ssh-ed25519 NEW rlark-operator:alice\n", "ssh-ed25519 OWN me@laptop\nssh-ed25519 NEW rlark-operator:alice\n"},
		{"", "ssh-ed25519 OWN me@laptop\n"},
	} {
		os.WriteFile(page, []byte(step.page), 0o644)
		command := exec.Command("sh", "-c", script)
		command.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "ACCOUNTS=server baidu")
		if out, err := command.CombinedOutput(); err != nil {
			t.Fatalf("place: %v %s", err, out)
		}
		got, _ := os.ReadFile(file)
		info, _ := os.Stat(file)
		if string(got) != step.want || info.Mode().Perm() != 0o600 {
			t.Fatalf("authorized_keys %q %v, want %q 0600", got, info.Mode().Perm(), step.want)
		}
	}
}

// A node with none of the declared accounts is annotated all the same, with an empty account.
func TestNodeSSHKeysReadsNodeWithoutAccounts(t *testing.T) {
	var script string
	for _, object := range render(t, "node-ssh-keys", map[string]string{"image": "busybox", "kubectlImage": "kubectl", "accounts": "server"}) {
		if object, ok := object.(*appsv1.DaemonSet); ok {
			script = object.Spec.Template.Spec.InitContainers[0].Args[0]
		}
	}
	dir := t.TempDir()
	for name, body := range map[string]string{
		"nsenter": "while [ \"$1\" != -- ]; do shift; done; shift; exec \"$@\"",
		"getent":  "exit 2",
	} {
		os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755)
	}
	command := exec.Command("sh", "-ec", strings.ReplaceAll(script, "/shared/", dir+"/"))
	command.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "ACCOUNTS=server", "SSHD=keep")
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("read: %v %s", err, out)
	}
	if keys := patchedAnnotations(t, dir)["rlark.io/ssh-keys"]; !strings.Contains(keys, `"account": ""`) || !json.Valid([]byte(keys)) {
		t.Fatalf("keys %s", keys)
	}
}

// storage-relay: Samba on the chosen node's network, sharing its directory as the declared share, with the account
// from the Secret; with a marker, the container restarts while the share lacks it (the node mounted the directory
// after the container bound it).
func TestStorageRelayRenders(t *testing.T) {
	values := map[string]string{"image": "registry/rlark/storage-relay@sha256:1", "nodeSelector": "kubernetes.io/hostname=hub",
		"address": "10.254.240.2", "path": "/mnt/xc_kpfs/regular", "share": "kpfs", "readOnly": "true", "secret": "storage-relay", "allowFrom": "10.254.240.0/24"}
	relay := func(values map[string]string) corev1.PodSpec {
		for _, object := range render(t, "storage-relay", values) {
			if d, ok := object.(*appsv1.Deployment); ok {
				return d.Spec.Template.Spec
			}
		}
		return corev1.PodSpec{}
	}
	pod := relay(values)
	script := pod.Containers[0].Command[2]
	if !pod.HostNetwork || pod.NodeSelector["kubernetes.io/hostname"] != "hub" || pod.Volumes[0].HostPath.Path != "/mnt/xc_kpfs/regular" ||
		pod.Volumes[1].Secret.SecretName != "storage-relay" || pod.Containers[0].ReadinessProbe.TCPSocket.Host != "10.254.240.2" ||
		pod.Containers[0].LivenessProbe != nil ||
		!strings.Contains(script, "hosts allow = 10.254.240.0/24\n") || !strings.Contains(script, "[kpfs]\n") || !strings.Contains(script, "read only = yes\n") {
		t.Fatalf("relay %+v\n%s", pod, script)
	}
	values["marker"] = "post_train/fleet/.fleet-root"
	if probe := relay(values).Containers[0].LivenessProbe; !slices.Equal(probe.Exec.Command, []string{"test", "-e", "/share/post_train/fleet/.fleet-root"}) {
		t.Fatalf("liveness %+v", probe)
	}
}

// shared-workspace: every node mounts the share for its person; only role server also makes the volume and runs Samba,
// on the chosen node and for the stated addresses. Its scripts are ones the shell accepts.
func TestSharedWorkspaceRenders(t *testing.T) {
	values := map[string]string{"image": "registry/rlark/busybox@sha256:1", "address": "10.254.240.1", "accounts": "alexfu cailiang"}
	mounts := render(t, "shared-workspace", values)
	if len(mounts) != 1 || mounts[0].(*appsv1.DaemonSet).Spec.Template.Spec.NodeSelector != nil {
		t.Fatalf("role mount %+v", mounts)
	}
	maps.Copy(values, map[string]string{"role": "server", "serverImage": "registry/rlark/storage-relay@sha256:2",
		"nodeSelector": "kubernetes.io/hostname=server008", "allowFrom": "10.254.240.1 10.254.240.6", "volumeSize": "100G"})
	var mount, server corev1.PodSpec
	for _, object := range render(t, "shared-workspace", values) {
		switch object := object.(type) {
		case *appsv1.DaemonSet:
			mount = object.Spec.Template.Spec
		case *appsv1.Deployment:
			server = object.Spec.Template.Spec
		}
	}
	volume, smbd := server.InitContainers[0], server.Containers[0]
	if mount.NodeSelector["kubernetes.io/hostname"] != "server008" || server.NodeSelector["kubernetes.io/hostname"] != "server008" ||
		!slices.Equal(volume.Args[2:], []string{"ubuntu-vg", "100G"}) || smbd.Image != values["serverImage"] ||
		!strings.Contains(smbd.Command[2], "hosts allow = 10.254.240.1 10.254.240.6\n") || smbd.ReadinessProbe.TCPSocket.Host != "10.254.240.1" {
		t.Fatalf("role server %+v\n%+v", mount, server)
	}
	for _, script := range []string{mount.Containers[0].Args[0], volume.Args[0], smbd.Command[2]} {
		if out, err := exec.Command("sh", "-n", "-c", script).CombinedOutput(); err != nil {
			t.Fatalf("a script: %v %s", err, out)
		}
	}
}
