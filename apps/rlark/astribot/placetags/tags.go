// Package placetags is the AprilTags (family 36h11) that say where in the hall a robot stands. A place is "row-number", as
// 2-3, and has tags of its own for the left and the right gripper of the robot that stands there, in three sizes, to stick
// whichever fits. No tag belongs to a robot: a robot on whose gripper a place's tag is seen stands at that place. The desk
// sheet is the same everywhere.
package placetags

import "fmt"

const (
	placesPerRow = 5
	// MaxRows is how many rows the family's 587 tags are enough for: a place takes 6, and 20 are kept for the desk.
	MaxRows = 18

	deskTags       = 12
	deskMillimeter = 40
	firstPlaceTag  = 20
)

var sizes = []int{28, 20, 14}

// Tag is one printed tag; SizeMM is the edge of its black square.
type Tag struct {
	Name   string `json:"name"`
	ID     int    `json:"id"`
	SizeMM int    `json:"size_mm"`
}

// Place is a place and its tags, the largest of each hand first.
type Place struct {
	Name  string `json:"name"`
	Left  []Tag  `json:"left"`
	Right []Tag  `json:"right"`
}

// Places are the places of the first rows. A tag's ID depends on its place alone, not on how many rows are asked for.
func Places(rows int) []Place {
	places := make([]Place, rows*placesPerRow)
	for index := range places {
		place := &places[index]
		place.Name = fmt.Sprintf("%d-%d", index/placesPerRow+1, index%placesPerRow+1)
		for i, size := range sizes {
			left := firstPlaceTag + 2*(i*MaxRows*placesPerRow+index)
			place.Left = append(place.Left, Tag{fmt.Sprintf("%s-L%d", place.Name, i+1), left, size})
			place.Right = append(place.Right, Tag{fmt.Sprintf("%s-R%d", place.Name, i+1), left + 1, size})
		}
	}
	return places
}
