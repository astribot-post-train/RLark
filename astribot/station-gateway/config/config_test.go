package config

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

func TestConfigValidation(t *testing.T) {
	key, err := wgtypes.GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	valid := fmt.Sprintf(`{"interface":"wg-site","address":"10.253.0.1/32","listenPort":51820,"mtu":1420,"peers":[{"publicKey":%q,"allowedIPs":["10.253.0.2/32"]}],"routes":["10.253.0.2/32"]}`, key.PublicKey().String())
	if _, err := Parse([]byte(valid)); err != nil {
		t.Fatal(err)
	}
	tests := []string{`{}`, `{"interface":"wg-site","address":"bad","listenPort":51820,"mtu":1420}`, `{"interface":"wg-site","address":"10.253.0.1/32","listenPort":51820,"mtu":1420,"routes":["0.0.0.0/0"]}`, `{"interface":"wg-site","address":"10.253.0.1/32","listenPort":51820,"mtu":1420,"unknown":1}`}
	for _, input := range tests {
		if _, err := Parse([]byte(input)); err == nil {
			t.Errorf("accepted invalid config %s", input)
		}
	}
}

func TestConfigurationSourcesPreferComputedThenLastApplied(t *testing.T) {
	dir := t.TempDir()
	document := func(address string) []byte {
		return []byte(`{"interface":"st-wg0","address":"` + address + `/32","listenPort":51820,"mtu":1380}`)
	}
	from := Sources{Static: filepath.Join(dir, "static.json"), Computed: filepath.Join(dir, "computed.json"), LastApplied: filepath.Join(dir, "last-applied.json")}
	if _, _, _, err := from.Read(); err == nil {
		t.Fatal("no file is not a configuration")
	}
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(from.Static, document("10.254.240.5"))
	if _, d, origin, err := from.Read(); err != nil || origin != "static" || d.Address.IPNet.String() != "10.254.240.5/32" {
		t.Fatalf("before enrollment the static file applies: %s %v", origin, err)
	}
	write(from.LastApplied, document("10.254.240.6"))
	if _, _, origin, _ := from.Read(); origin != "last-applied" {
		t.Fatalf("after a restart without Station API: %s", origin)
	}
	write(from.Computed, document("10.254.240.7"))
	if _, d, origin, _ := from.Read(); origin != "computed" || d.Address.IPNet.String() != "10.254.240.7/32" {
		t.Fatalf("enrolled node: %s", origin)
	}
	write(from.Computed, []byte(`{"interface":"st-wg0","routes":["0.0.0.0/0"]}`))
	if _, _, origin, _ := from.Read(); origin != "last-applied" {
		t.Fatalf("an invalid computed document must not be applied: %s", origin)
	}
	// A pod's gateway has no static file.
	if _, _, origin, _ := (&Sources{Computed: from.Computed, LastApplied: from.LastApplied}).Read(); origin != "last-applied" {
		t.Fatalf("pod gateway: %s", origin)
	}
	// Without enrollment only the static file is ever read.
	if _, _, origin, _ := (&Sources{Static: from.Static}).Read(); origin != "static" {
		t.Fatalf("static-only deployment: %s", origin)
	}
}

func TestDuplicatePeerRejected(t *testing.T) {
	key, err := wgtypes.GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	p := fmt.Sprintf(`{"publicKey":%q,"allowedIPs":["10.253.0.2/32"]}`, key.PublicKey().String())
	data := fmt.Sprintf(`{"interface":"wg-site","address":"10.253.0.1/32","listenPort":51820,"mtu":1420,"peers":[%s,%s]}`, p, p)
	if _, err = Parse([]byte(data)); err == nil {
		t.Fatal("accepted duplicate peer")
	}
}

func TestTrailingJSONRejected(t *testing.T) {
	data := []byte(`{"interface":"wg-site","address":"10.253.0.1/32","listenPort":51820,"mtu":1420} {}`)
	if _, err := Parse(data); err == nil {
		t.Fatal("accepted trailing JSON object")
	}
}

func TestUplinkRouteValidation(t *testing.T) {
	base := `{"interface":"wg-site","address":"10.254.240.1/32","listenPort":51820,"mtu":1420,"uplinkRoutes":[%s]}`
	if _, err := Parse([]byte(fmt.Sprintf(base, `{"destination":"10.11.14.128/32","gateway":"192.168.0.11"}`))); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		`{"destination":"10.11.0.0/16","gateway":"192.168.0.11"}`,
		`{"destination":"10.11.14.128/32","gateway":"bad"}`,
		`{"destination":"10.11.14.128/32","gateway":"192.168.0.11","source":"192.168.31.250"}`,
	} {
		if _, err := Parse([]byte(fmt.Sprintf(base, bad))); err == nil {
			t.Errorf("accepted invalid uplink %s", bad)
		}
	}
}

// testdata/computed-s1u-01-x86.json is written by astribot/station's
// network package (TestComputedDocumentIsTheGatewayContract).
func TestParsesComputedDocument(t *testing.T) {
	data, err := os.ReadFile("../testdata/computed-s1u-01-x86.json")
	if err != nil {
		t.Fatal(err)
	}
	d, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if d.Interface != "st-wg0" || len(d.Peers) != 5 || len(d.Routes) != 7 || len(d.Uplinks) != 4 || d.Peers[0].Endpoint.String() != "10.11.14.128:51820" || *d.Peers[0].PersistentKeepaliveInterval != 25*time.Second {
		t.Fatalf("computed document parsed as %+v", d)
	}
}

func TestParseForwards(t *testing.T) {
	const base = `{"interface":"st-wg0","address":"10.254.240.1/32","listenPort":51820,"mtu":1380,"peers":[],"routes":[],"forwards":`
	if d, err := Parse([]byte(base + `[{"destination":"10.11.5.12/32","sources":["10.254.240.2"]}]}`)); err != nil || len(d.Forwards) != 1 {
		t.Fatalf("%+v %v", d, err)
	}
	for _, refused := range []string{
		`[{"destination":"0.0.0.0/0","sources":["10.254.240.2"]}]`,
		`[{"destination":"10.11.5.12","sources":["10.254.240.2"]}]`,
		`[{"destination":"10.11.5.12/32","sources":[]}]`,
		`[{"destination":"10.11.5.12/32","sources":["10.254.240.2/32"]}]`,
		`[{"destination":"10.11.5.12/32","sources":["10.254.240.2"],"port":445}]`,
	} {
		if _, err := Parse([]byte(base + refused + `}`)); err == nil {
			t.Errorf("accepted %s", refused)
		}
	}
}

// The document's fields at each level. A field that is added goes in a new
// line here, with DocumentLevel raised in the same commit.
func TestDocumentLevelNamesTheDocument(t *testing.T) {
	levels := []string{
		1: "address dns interface listenPort mtu names names.address names.name nodeUID peers peers.allowedIPs peers.endpoint peers.keepaliveSeconds peers.nodeUID peers.publicKey publicKey routes uplinkRoutes uplinkRoutes.destination uplinkRoutes.gateway",
		2: "address discovery discovery.hostKeys discovery.intervalSeconds discovery.ports discovery.ranges discovery.relayFrom discovery.relayPort dns interface listenPort mtu names names.address names.name nodeUID peers peers.allowedIPs peers.endpoint peers.keepaliveSeconds peers.nodeUID peers.publicKey publicKey routes uplinkRoutes uplinkRoutes.destination uplinkRoutes.gateway",
		3: "address discovery discovery.hostKeys discovery.includeUnclassified discovery.intervalSeconds discovery.ports discovery.ranges discovery.relayFrom discovery.relayPort discovery.relayToken discovery.sshPorts dns interface listenPort mtu names names.address names.name nodeUID peers peers.allowedIPs peers.endpoint peers.keepaliveSeconds peers.nodeUID peers.publicKey publicKey routes uplinkRoutes uplinkRoutes.destination uplinkRoutes.gateway",
		4: "address discovery discovery.hostKeys discovery.includeUnclassified discovery.intervalSeconds discovery.ports discovery.ranges discovery.relayFrom discovery.relayPort discovery.relayToken discovery.sshPorts dns forwards forwards.destination forwards.sources interface listenPort mtu names names.address names.name nodeUID peers peers.allowedIPs peers.endpoint peers.keepaliveSeconds peers.nodeUID peers.publicKey publicKey routes uplinkRoutes uplinkRoutes.destination uplinkRoutes.gateway",
	}
	var fields []string
	var walk func(prefix string, of reflect.Type)
	walk = func(prefix string, of reflect.Type) {
		for _, field := range reflect.VisibleFields(of) {
			if field.Anonymous {
				continue // its fields are among the visible ones
			}
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			fields = append(fields, prefix+name)
			if element := field.Type; (element.Kind() == reflect.Slice || element.Kind() == reflect.Pointer) && element.Elem().Kind() == reflect.Struct {
				walk(prefix+name+".", element.Elem())
			}
		}
	}
	walk("", reflect.TypeOf(document{}))
	sort.Strings(fields)
	if len(levels)-1 != tunneldoc.DocumentLevel || strings.Join(fields, " ") != levels[tunneldoc.DocumentLevel] {
		t.Fatalf("DocumentLevel %d does not name the document: %s", tunneldoc.DocumentLevel, strings.Join(fields, " "))
	}
}

func TestParseTakesNamesAndNameServers(t *testing.T) {
	d, err := Parse([]byte(`{"interface":"st-wg0","address":"10.254.240.3/32","listenPort":51820,"mtu":1380,"peers":[],"routes":[],"names":[{"name":"cp.c1.rlark.internal","address":"10.254.240.5"}],"dns":["192.168.31.1"]}`))
	if err != nil || len(d.Names) != 1 || d.Names[0].Address != "10.254.240.5" || len(d.DNS) != 1 {
		t.Fatalf("%+v %v", d, err)
	}
	for _, bad := range []string{`"names":[{"name":"a b","address":"10.0.0.1"}]`, `"names":[{"name":"a","address":"x"}]`, `"dns":["x"]`} {
		if _, err := Parse([]byte(`{"interface":"st-wg0","address":"10.254.240.3/32","listenPort":51820,"mtu":1380,"peers":[],"routes":[],` + bad + `}`)); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}
