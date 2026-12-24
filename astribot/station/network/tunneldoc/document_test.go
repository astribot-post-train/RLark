package tunneldoc

import (
	"reflect"
	"sort"
	"strings"
	"testing"
)

// The document's fields at each level. A field that is added goes in a new
// line here, with DocumentLevel raised in the same commit.
func TestDocumentLevelNamesTheDocument(t *testing.T) {
	levels := []string{
		1: "address dns interface listenPort mtu names names.address names.name peers peers.allowedIPs peers.endpoint peers.keepaliveSeconds peers.publicKey routes uplinkRoutes uplinkRoutes.destination uplinkRoutes.gateway",
		2: "address discovery discovery.hostKeys discovery.intervalSeconds discovery.ports discovery.ranges discovery.relayFrom discovery.relayPort dns interface listenPort mtu names names.address names.name peers peers.allowedIPs peers.endpoint peers.keepaliveSeconds peers.publicKey routes uplinkRoutes uplinkRoutes.destination uplinkRoutes.gateway",
		3: "address discovery discovery.hostKeys discovery.includeUnclassified discovery.intervalSeconds discovery.ports discovery.ranges discovery.relayFrom discovery.relayPort discovery.relayToken discovery.sshPorts dns interface listenPort mtu names names.address names.name peers peers.allowedIPs peers.endpoint peers.keepaliveSeconds peers.publicKey routes uplinkRoutes uplinkRoutes.destination uplinkRoutes.gateway",
		4: "address discovery discovery.hostKeys discovery.includeUnclassified discovery.intervalSeconds discovery.ports discovery.ranges discovery.relayFrom discovery.relayPort discovery.relayToken discovery.sshPorts dns forwards forwards.destination forwards.sources interface listenPort mtu names names.address names.name peers peers.allowedIPs peers.endpoint peers.keepaliveSeconds peers.publicKey routes uplinkRoutes uplinkRoutes.destination uplinkRoutes.gateway",
	}
	var fields []string
	var walk func(prefix string, of reflect.Type)
	walk = func(prefix string, of reflect.Type) {
		for _, field := range reflect.VisibleFields(of) {
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			fields = append(fields, prefix+name)
			if element := field.Type; (element.Kind() == reflect.Slice || element.Kind() == reflect.Pointer) && element.Elem().Kind() == reflect.Struct {
				walk(prefix+name+".", element.Elem())
			}
		}
	}
	walk("", reflect.TypeOf(NodeConfig{}))
	sort.Strings(fields)
	if len(levels)-1 != DocumentLevel || strings.Join(fields, " ") != levels[DocumentLevel] {
		t.Fatalf("DocumentLevel %d does not name the document: %s", DocumentLevel, strings.Join(fields, " "))
	}
}
