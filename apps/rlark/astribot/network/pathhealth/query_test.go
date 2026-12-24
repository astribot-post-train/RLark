package pathhealth

import (
	"testing"

	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
)

func TestNetworkPathSortingAndCursorScope(t *testing.T) {
	paths := []Path{
		{PathID: "b", Business: &BusinessSample{UpBPS: 20}},
		{PathID: "a", Business: &BusinessSample{UpBPS: 20}},
		{PathID: "c"},
	}
	Sort(paths, "upBps", true)
	if paths[0].PathID != "a" || paths[1].PathID != "b" || paths[2].PathID != "c" {
		t.Fatalf("descending stable sort order = %q, %q, %q", paths[0].PathID, paths[1].PathID, paths[2].PathID)
	}

	query := Query{Transport: string(observability.DirectTCP), Sort: "upBps", Order: "desc", Limit: 1}
	cursor := query.Cursor(1)
	if offset, err := query.Offset(cursor); err != nil || offset != 1 {
		t.Fatalf("valid cursor returned offset=%d, err=%v", offset, err)
	}
	if _, err := (Query{Sort: "upBps", Order: "desc", Limit: 1}).Offset(cursor); err == nil {
		t.Fatal("cursor from another combined filter scope was accepted")
	}
}
