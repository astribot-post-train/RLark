// Package placetags is the AprilTags (family 36h11) that say where in the hall a robot stands. A place is "row-number", as
// 2-3, and has a tag of its own for the left and the right gripper of the robot that stands there. No tag belongs to a
// robot: a robot on whose gripper a place's tag is seen stands at that place. The desk sheet is the same everywhere.
package placetags

import "fmt"

const (
	placesPerRow = 5
	// MaxRows is how many rows have places.
	MaxRows = 24

	// The desk sheet's tags, after the last place's: as many as a page holds at a size the head camera reads from its table.
	firstDeskTag   = 300
	deskColumns    = 5
	deskTags       = 7 * deskColumns
	deskMillimeter = 30

	firstPlaceTag     = 20
	gripperMillimeter = 16 // 18 with the white around it, which is what a gripper has room for
)

// Tag is one printed tag; SizeMM is the edge of its black square.
type Tag struct {
	ID     int `json:"id"`
	SizeMM int `json:"size_mm"`
}

// Place is a place and the tags of its left and right gripper.
type Place struct {
	Name  string `json:"name"`
	Left  Tag    `json:"left"`
	Right Tag    `json:"right"`
}

// Places are the places of the first rows. A tag's ID depends on its place alone, not on how many rows are asked for.
func Places(rows int) []Place {
	places := make([]Place, rows*placesPerRow)
	for index := range places {
		name, id := fmt.Sprintf("%d-%d", index/placesPerRow+1, index%placesPerRow+1), firstPlaceTag+2*index
		places[index] = Place{name, Tag{id, gripperMillimeter}, Tag{id + 1, gripperMillimeter}}
	}
	return places
}
