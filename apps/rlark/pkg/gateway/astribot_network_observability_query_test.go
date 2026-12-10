package gateway

import (
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
)

func TestNetworkPathSortingAndCursorScope(t *testing.T) {
	paths := []networkPathSummary{
		{PathID: "b", Business: &networkBusinessSample{UpBPS: 20}},
		{PathID: "a", Business: &networkBusinessSample{UpBPS: 20}},
		{PathID: "c"},
	}
	sortNetworkPaths(paths, "upBps", true)
	if paths[0].PathID != "a" || paths[1].PathID != "b" || paths[2].PathID != "c" {
		t.Fatalf("descending stable sort order = %q, %q, %q", paths[0].PathID, paths[1].PathID, paths[2].PathID)
	}

	query := networkPathQuery{Transport: string(observability.DirectTCP), Sort: "upBps", Order: "desc", Limit: 1}
	scope := networkCursorScope("snapshot-a", query)
	encoded, err := json.Marshal(networkCursor{Scope: scope, Offset: 1})
	if err != nil {
		t.Fatal(err)
	}
	cursor := base64.RawURLEncoding.EncodeToString(encoded)
	if offset, err := networkOffset(cursor, scope); err != nil || offset != 1 {
		t.Fatalf("valid cursor returned offset=%d, err=%v", offset, err)
	}
	if _, err := networkOffset(cursor, networkCursorScope("snapshot-b", query)); err == nil {
		t.Fatal("cursor from another snapshot was accepted")
	}
	if _, err := networkOffset(cursor, networkCursorScope("snapshot-a", networkPathQuery{Sort: "upBps", Order: "desc", Limit: 1})); err == nil {
		t.Fatal("cursor from another combined filter scope was accepted")
	}
}

func TestZeroBusinessSampleRemainsPresent(t *testing.T) {
	start := time.Unix(1_800_000_000, 0)
	end := start.Add(10 * time.Second)
	row := db.NetworkWindow{Window: observability.Window{
		Start: start, End: end, Business: &observability.BusinessWindow{},
	}}
	if sample := networkBusiness(row, end); sample == nil || sample.UpBPS != 0 || sample.DownBPS != 0 {
		t.Fatalf("zero traffic was not represented as a present sample: %#v", sample)
	}
	row.Window.Business = nil
	if sample := networkBusiness(row, end); sample != nil {
		t.Fatalf("missing business observation was represented as zero: %#v", sample)
	}
}
