package placetags

import (
	"bytes"
	"testing"
)

func TestEveryTagHasAnIDOfItsOwn(t *testing.T) {
	owner := map[int]string{}
	for id := range deskTags {
		owner[id] = "desk"
	}
	for _, place := range Places(MaxRows) {
		for _, tag := range append(place.Left, place.Right...) {
			if owner[tag.ID] != "" || tag.ID >= len(codes) {
				t.Fatalf("%s has the ID %d, of %d in the family; it is of %q", tag.Name, tag.ID, len(codes), owner[tag.ID])
			}
			owner[tag.ID] = tag.Name
		}
	}
	// Tags that are stuck keep their meaning: 2-3 is the eighth place.
	if owner[34] != "2-3-L1" || owner[215] != "2-3-R2" || owner[395] != "2-3-R3" {
		t.Fatalf("%s %s %s", owner[34], owner[215], owner[395])
	}
}

func TestSixPlacesArePrintedToAPageAndTheDeskOnOne(t *testing.T) {
	for sheet, pages := range map[string]int{string(GripperSheets(Places(13))): 11, string(DeskSheet()): 1} {
		if found := bytes.Count([]byte(sheet), []byte("/Type /Page ")); found != pages {
			t.Errorf("%d pages, not %d", found, pages)
		}
	}
}
