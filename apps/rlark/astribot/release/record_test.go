package release

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"maps"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/rlinf/rlark/apps/rlark/astribot/registry"
	"github.com/rlinf/rlark/apps/rlark/astribot/registry/registrytest"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/declared"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/membercredential"
)

func TestReadTree(t *testing.T) {
	files := map[string]string{
		"api/config/crd/bases/rlinf.io_clusters.yaml": "apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\nmetadata:\n  name: clusters.rlinf.io\nspec:\n  group: rlinf.io\n",
		"astribot/station/deploy/management-rbac.yaml": "---\napiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRole\nmetadata:\n  name: station-api\n---\n" +
			"apiVersion: rbac.authorization.k8s.io/v1\nkind: RoleBinding\nmetadata:\n  name: station-api\n  namespace: station-system\n",
		"astribot/station/deploy/station-agent.yaml": "kind: DaemonSet\n",
		"astribot/station/deploy/member-rbac.yaml":   "apiVersion: rbac.authorization.k8s.io/v1\nkind: Role\nmetadata:\n  name: station-api-join-token\n  namespace: kube-system\n",
		"astribot/station/deploy/node-operation-member-rbac.yaml": "apiVersion: v1\nkind: ServiceAccount\nmetadata:\n  name: station-node-operator\n  namespace: station-system\n---\n" +
			"apiVersion: rbac.authorization.k8s.io/v1\nkind: Role\nmetadata:\n  name: station-node-reset\n  namespace: rlark-system\n",
		"README.md": "not a definition",
		"apps/rlark/astribot/addoncatalog/catalog/s1u-robot/addon.yaml":     "name: s1u-robot\nversion: v1.4.0\n",
		"apps/rlark/astribot/addoncatalog/catalog/site-registry/addon.yaml": "name: site-registry\nversion: v0.2.1\n",
		"astribot/release/environments/live.yaml":                           "name: live\n",
		"astribot/release/environments/live.registry-ca.crt":                "a CA\n",
		"apps/rlark/pkg/addons/catalog/nvidia-gpu/addon.yaml":               "name: nvidia-gpu\nversion: v0.1.2\n",
		"astribot/release/pinned.yaml": "images:\n  cluster-check: registry.rlark.internal:5443/mirror/ubuntu@sha256:45e9\n  relay: registry.rlark.internal:5443/rlark/agent@sha256:0734\n" +
			"addons:\n  site-registry: {values: {relayImage: \"{{images.relay}}\"}}\n  nvidia-gpu: {values: {toolkitImage: \"{{images.cluster-check}}\"}}\n",
	}
	// What the release may do in a member cluster, as shipped.
	releaseRBAC, err := os.ReadFile("../../../../" + membercredential.RBACFile)
	if err != nil {
		t.Fatal(err)
	}
	files[membercredential.RBACFile] = string(releaseRBAC)
	tree, err := ReadTree(registrytest.WriteTree(t, "0123456789012345678901234567890123456789", files))
	if err != nil {
		t.Fatal(err)
	}
	releaseDefinitions, err := declared.Definitions(membercredential.RBACFile, releaseRBAC)
	if err != nil {
		t.Fatal(err)
	}
	ofTheRelease := map[string]bool{}
	for _, definition := range releaseDefinitions {
		ofTheRelease[declared.Name(definition)] = true
	}
	var names []string
	for _, definition := range tree.Definitions {
		names = append(names, declared.Name(definition))
	}
	var members []string
	for _, definition := range tree.MemberDefinitions {
		if !ofTheRelease[declared.Name(definition)] {
			members = append(members, declared.Name(definition))
		}
	}
	if !slices.Equal(slices.Sorted(slices.Values(members)), []string{"Role kube-system/station-api-join-token", "Role rlark-system/station-node-reset", "ServiceAccount station-system/station-node-operator"}) {
		t.Errorf("member definitions %v", tree.MemberDefinitions)
	}
	// The tree's three, then each of RLark's components' role and binding in kcp, as this rlarkadm states them.
	if tree.Commit != "0123456789012345678901234567890123456789" || len(names) != 3+7 || tree.AddonVersions["s1u-robot"] != "v1.4.0" || !strings.Contains(strings.Join(names, ","), "RoleBinding station-system/station-api") ||
		!slices.Contains(names, "ClusterRole /rlark-gateway") || !slices.Contains(names, "ClusterRoleBinding /rlark-server") {
		t.Errorf("commit %s, definitions %v", tree.Commit, names)
	}
	if len(releaseDefinitions) != 14 || len(tree.MemberDefinitions) != 17 || tree.Files["release-member-rbac.yaml"] != string(releaseRBAC) || tree.Files["station-agent.yaml"] != "kind: DaemonSet\n" ||
		!slices.Equal(tree.Environments, []string{"live"}) {
		t.Errorf("the release's member definitions %d, files %v", len(releaseDefinitions), slices.Sorted(maps.Keys(tree.Files)))
	}
	if _, err := ReadTree(registrytest.WriteTree(t, "", files)); err == nil || !strings.Contains(err.Error(), "no commit") {
		t.Errorf("a tar without its commit: %v", err)
	}

	// The candidate of the tree: the base with the tree's images, Addon versions and generation.
	_, environment, base := writeFiles(t)
	record, err := CurrentRelease(environment, base, tree)
	if err != nil {
		t.Fatal(err)
	}
	if record["release"] != base.Name || record["commit"] != tree.Commit || record["registry"] != "registry.rlark.internal:5443" ||
		!strings.Contains(record["addons.json"], `"s1u-robot":{"version":"v1.4.0","values":{"deviceImage":"`+device+`"`) || !strings.Contains(record["addons.json"], `"site-registry":{"version":"v0.2.1","values":{`) ||
		!strings.Contains(record["images.json"], base.Images["cluster-agent"]) || record["node-operation-member-rbac.yaml"] != files["astribot/station/deploy/node-operation-member-rbac.yaml"] {
		t.Errorf("the record %v", record)
	}
	candidate, err := Candidate(base, tree, "ci-0123456", "fleetcommit", map[string]string{"rlark-ui": newUI, "s1u-robot": newRobot})
	if err != nil {
		t.Fatal(err)
	}
	path, err := candidate.Write()
	if err != nil {
		t.Fatal(err)
	}
	written, err := LoadRelease(path)
	if err != nil {
		t.Fatal(err)
	}
	if written.Name != "ci-0123456" || written.Source.RLark != tree.Commit || written.Source.Fleet != "fleetcommit" ||
		written.Images["s1u-robot"] != newRobot || written.Images["rlark-server"] != base.Images["rlark-server"] ||
		written.Addons["s1u-robot"].Version != "v1.4.0" || written.Addons["s1u-robot"].After[0] != "site-registry" {
		t.Errorf("candidate: %+v", written)
	}
	// A quick release builds one image and keeps the base's of every other component the site runs.
	for _, component := range []string{"astribot-iam", "rlark-upgrade"} {
		if image := written.Images[component]; image == "" || image != base.Images[component] {
			t.Errorf("the candidate's %s is %q, the base's %q", component, image, base.Images[component])
		}
	}
	// What the tree pins: its images, its values of the base's Addons and of Addons the base has not.
	if written.Images["cluster-check"] != "registry.rlark.internal:5443/mirror/ubuntu@sha256:45e9" || written.Addons["site-registry"].Values["relayImage"] != "{{images.relay}}" ||
		written.Addons["site-registry"].Values["prewarm"] == "" || written.Addons["nvidia-gpu"].Version != "v0.1.2" {
		t.Errorf("pinned: %+v", written)
	}
	if base.Addons["site-registry"].Values["relayImage"] != "" {
		t.Errorf("the base was changed: %+v", base.Addons["site-registry"])
	}
	// An image built of the tree that the base has not (an environment's installer) is the candidate's.
	if built, err := Candidate(base, tree, "x", "", map[string]string{"installer-live": newUI}); err != nil || built.Images["installer-live"] != newUI {
		t.Errorf("an installer built of the tree: %v %v", built.Images, err)
	}
	// An image of the base that nothing names any more (no component, nothing pinned or built, no environment of the
	// tree, no Addon of the candidate) is not the candidate's; the installer of an environment of the tree, not built
	// again, and the images its Addons name are.
	base.Images["release-ci"], base.Images["installer-staging"], base.Images["installer-live"] = newUI, newUI, newUI
	if built, err := Candidate(base, tree, "x", "", nil); err != nil || built.Images["release-ci"] != "" || built.Images["installer-staging"] != "" ||
		built.Images["installer-live"] != newUI || built.Images["fleet-robot"] != device || built.Images["tools"] != oldRLark {
		t.Errorf("the base's images the candidate carries: %v %v", built.Images, err)
	}
	delete(tree.AddonVersions, "site-registry")
	if _, err := Candidate(base, tree, "x", "", nil); err == nil || !strings.Contains(err.Error(), "site-registry") {
		t.Errorf("an Addon the tree's catalog lacks: %v", err)
	}
}

// An image is copied between two registries by digest: an index with the manifest it lists, its blobs streamed,
// nothing the target holds sent again; an image the release does not name of the registry is no business of the
// site's registry.
func TestImagesAreCopiedIntoTheSitesRegistry(t *testing.T) {
	ctx := context.Background()
	registries := map[string]*registrytest.Registry{}
	reach := map[string]*registry.Client{}
	for _, name := range []string{"source", "site"} {
		registries[name] = registrytest.New()
		server := httptest.NewServer(registries[name])
		defer server.Close()
		client, err := registry.NewClient(ctx, "registry.rlark.internal:5443", registry.Access{Address: server.URL}, nil)
		if err != nil {
			t.Fatal(err)
		}
		reach[name] = client
	}
	source := registries["source"]
	digest := func(data []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(data)) }
	config, layer := []byte(`{"architecture":"amd64"}`), []byte("a layer of the image")
	for _, blob := range [][]byte{config, layer} {
		source.Data[digest(blob)] = blob
	}
	image := fmt.Sprintf(`{"schemaVersion":2,"mediaType":%q,"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":%q,"size":%d},"layers":[{"mediaType":"application/vnd.oci.image.layer.v1.tar","digest":%q,"size":%d}]}`,
		registry.MediaTypeOCIManifest, digest(config), len(config), digest(layer), len(layer))
	index := fmt.Sprintf(`{"schemaVersion":2,"mediaType":%q,"manifests":[{"mediaType":%q,"digest":%q,"size":%d,"platform":{"architecture":"amd64","os":"linux"}}]}`,
		registry.MediaTypeOCIIndex, registry.MediaTypeOCIManifest, digest([]byte(image)), len(image))
	source.Manifests["/v2/rlark/agent/manifests/"+digest([]byte(image))] = image
	source.Manifests["/v2/rlark/agent/manifests/"+digest([]byte(index))] = index

	run := &Run{Site: &Site{Registry: reach["source"], SiteRegistry: reach["site"]}, log: logTo{out: io.Discard},
		Images: []string{"registry.rlark.internal:5443/rlark/agent@" + digest([]byte(index)), "docker.io/library/busybox@sha256:" + strings.Repeat("0", 64)}}
	changes, err := run.changes(ctx, stageNamed(t, "images"), State{})
	if err != nil || len(changes) != 1 || changes[0].What != "site registry rlark/agent" {
		t.Fatalf("changes %v %v", changes, err)
	}
	if err := run.act(ctx, stageNamed(t, "images").kind, State{}); err != nil {
		t.Fatal(err)
	}
	site := registries["site"]
	for _, path := range []string{"/v2/rlark/agent/manifests/" + digest([]byte(index)), "/v2/rlark/agent/manifests/" + digest([]byte(image))} {
		if site.Manifests[path] != source.Manifests[path] {
			t.Errorf("the site's registry holds %q at %s", site.Manifests[path], path)
		}
	}
	if !bytes.Equal(site.Data[digest(layer)], layer) || !bytes.Equal(site.Data[digest(config)], config) {
		t.Errorf("the site's registry lacks the blobs: %v", slices.Collect(maps.Keys(site.Data)))
	}
	if changes, err := run.changes(ctx, stageNamed(t, "images"), State{}); err != nil || len(changes) != 0 {
		t.Fatalf("after the copy: %v %v", changes, err)
	}
	uploaded := len(site.Uploaded)
	if _, err := reach["source"].Copy(ctx, reach["site"], "rlark/agent", digest([]byte(image)), "rlark/agent", "1.0"); err != nil || len(site.Uploaded) != uploaded {
		t.Errorf("copied again: %v, %d uploads more", err, len(site.Uploaded)-uploaded)
	}
	if site.Manifests["/v2/rlark/agent/manifests/1.0"] != image {
		t.Errorf("the tag names %q", site.Manifests["/v2/rlark/agent/manifests/1.0"])
	}
}
