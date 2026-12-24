package gateway

import (
	"encoding/base64"
	"encoding/json"
	"testing"

	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
	"github.com/rlinf/rlark/apps/rlark/astribot/network/pathhealth"
)

func TestNetworkPathSortingAndCursorScope(t *testing.T) {
	paths := []pathhealth.Path{
		{PathID: "b", Business: &pathhealth.BusinessSample{UpBPS: 20}},
		{PathID: "a", Business: &pathhealth.BusinessSample{UpBPS: 20}},
		{PathID: "c"},
	}
	pathhealth.Sort(paths, "upBps", true)
	if paths[0].PathID != "a" || paths[1].PathID != "b" || paths[2].PathID != "c" {
		t.Fatalf("descending stable sort order = %q, %q, %q", paths[0].PathID, paths[1].PathID, paths[2].PathID)
	}

	query := networkPathQuery{Transport: string(observability.DirectTCP), Sort: "upBps", Order: "desc", Limit: 1}
	scope := networkCursorScope(query)
	encoded, err := json.Marshal(networkCursor{Scope: scope, Offset: 1})
	if err != nil {
		t.Fatal(err)
	}
	cursor := base64.RawURLEncoding.EncodeToString(encoded)
	if offset, err := networkOffset(cursor, scope); err != nil || offset != 1 {
		t.Fatalf("valid cursor returned offset=%d, err=%v", offset, err)
	}
	if _, err := networkOffset(cursor, networkCursorScope(networkPathQuery{Sort: "upBps", Order: "desc", Limit: 1})); err == nil {
		t.Fatal("cursor from another combined filter scope was accepted")
	}
}
