package placetags

import (
	"bytes"
	"testing"
)

func TestEveryTagHasAnIDOfItsOwn(t *testing.T) {
	owner := map[int]string{}
	for i := range deskTags {
		owner[firstDeskTag+i] = "desk"
	}
	for _, place := range Places(MaxRows) {
		for hand, tag := range map[string]Tag{"left": place.Left, "right": place.Right} {
			if owner[tag.ID] != "" || tag.ID >= len(codes) {
				t.Fatalf("%s has the ID %d, of %d in the family; it is of %q", place.Name, tag.ID, len(codes), owner[tag.ID])
			}
			owner[tag.ID] = place.Name + " " + hand
		}
	}
	// Tags that are stuck keep their meaning: 2-3 is the eighth place.
	if owner[34] != "2-3 left" || owner[35] != "2-3 right" {
		t.Fatalf("%q %q", owner[34], owner[35])
	}
}

func TestSixRowsArePrintedToAPageAndTheDeskOnOne(t *testing.T) {
	for sheet, pages := range map[string]int{string(GripperSheets(Places(24))): 4, string(DeskSheet()): 1} {
		if found := bytes.Count([]byte(sheet), []byte("/Type /Page ")); found != pages {
			t.Errorf("%d pages, not %d", found, pages)
		}
	}
}
