package placetags

import (
	"bytes"
	_ "embed"
	"fmt"
	"strconv"
	"strings"
)

// family is the 36 bits of every tag of 36h11, by ID: rows from the top, the leftmost bit highest, 1 is white.
//
//go:embed tag36h11.txt
var family string

var codes = strings.Fields(family)

const (
	pageShort, pageLong = 210.0, 297.0 // A4
	margin              = 15.0
	rowsPerPage         = 6
)

// page is the drawing of one page, in millimeters from its top left corner.
type page struct {
	bytes.Buffer
	width, height float64
}

func newPage(title string, width, height float64) *page {
	p := &page{width: width, height: height}
	p.text(margin, 7, 8, title+"   AprilTag 36h11   PRINT AT 100%, NO FIT-TO-PAGE")
	p.rect(margin, 9.8, 50, 0.4, 0)
	p.text(margin+52, 10.8, 6.5, "50 mm: measure after printing")
	return p
}

// rect fills a rectangle with a gray, 0 black to 1 white.
func (p *page) rect(left, top, width, height, gray float64) {
	fmt.Fprintf(p, "%g g %.4f %.4f %.4f %.4f re f\n", gray, left, p.height-top-height, width, height)
}

// text writes on a baseline; its size is in points. The page's scale is millimeters, a point being 25.4/72 of one.
func (p *page) text(left, baseline, points float64, text string) {
	fmt.Fprintf(p, "0 g BT /F %.4f Tf %.4f %.4f Td (%s) Tj ET\n", points*25.4/72, left, p.height-baseline, text)
}

// tag draws the tag with the corner of its black square at left, top.
func (p *page) tag(left, top float64, tag Tag) {
	cell := float64(tag.SizeMM) / 8
	p.rect(left, top, 8*cell, 8*cell, 0)
	bits, _ := strconv.ParseUint(codes[tag.ID], 16, 64)
	for i := range 36 {
		if bits>>(35-i)&1 == 1 {
			p.rect(left+float64(1+i%6)*cell, top+float64(1+i/6)*cell, cell, cell, 1)
		}
	}
}

// The characters 左 (left) and 右 (right) as outlines, 1000 units to the em (Noto Sans CJK SC Bold, SIL Open Font License):
// the PDF's built-in fonts have no Chinese, and a printer's substitute for one is not to be relied on.
const (
	leftHand  = "351 850 m 343 795 334 738 322 681 c 59 681 l 59 566 l 296 566 l 243 368 159 179 18 58 c 43 34 79 -11 97 -38 c 213 66 295 204 354 356 c 354 297 l 551 297 l 551 48 l 246 48 l 246 -68 l 959 -68 l 959 48 l 674 48 l 674 297 l 923 297 l 923 412 l 374 412 l 392 462 407 514 421 566 c 943 566 l 943 681 l 448 681 l 459 732 468 783 477 834 c h"
	rightHand = "383 850 m 372 794 358 736 341 679 c 57 679 l 57 562 l 299 562 l 238 416 150 283 22 197 c 46 173 84 129 101 101 c 160 144 212 194 257 251 c 257 -91 l 377 -91 l 377 -35 l 750 -35 l 750 -86 l 876 -86 l 876 400 l 355 400 l 383 452 408 506 429 562 c 945 562 l 945 679 l 469 679 l 484 728 497 777 509 826 c h 377 81 m 377 284 l 750 284 l 750 81 l h"
)

// cutTag draws the tag in a dashed cut outline with a millimeter of white around it, and outside it, under the tag, its place and hand.
func (p *page) cutTag(left, top float64, tag Tag, place, hand string) {
	const points, em = 9.0, 9.0 * 25.4 / 72
	width := float64(tag.SizeMM) + 2
	p.tag(left+1, top+1, tag)
	fmt.Fprintf(p, "0.6 G 0.15 w [1.4 1] 0 d %.4f %.4f %.4f %.4f re S\n", left, p.height-top-width, width, width)
	baseline, label := top+width+4, place+"-"
	p.text(left, baseline, points, label)
	// Helvetica Bold: a hyphen is 0.333 em wide, a digit 0.556.
	hyphens := float64(strings.Count(label, "-"))
	end := left + (0.333*hyphens+0.556*(float64(len(label))-hyphens))*em
	fmt.Fprintf(p, "q %.6f 0 0 %.6f %.4f %.4f cm 0 g %s f Q\n", em/1000, em/1000, end, p.height-baseline, hand)
}

// DeskSheet is the one page that lies on the table while cameras are calibrated, wherever that is.
func DeskSheet() []byte {
	p := newPage("Desk sheet, the same everywhere: keep it whole", pageShort, pageLong)
	for i := range deskTags {
		p.tag(margin+float64(i%deskColumns)*37.5, 22+float64(i/deskColumns)*37.5, Tag{ID: firstDeskTag + i, SizeMM: deskMillimeter})
	}
	return pdf([]*page{p})
}

// GripperSheets has a line for each row of the hall: its five places as they stand, each with its left and right tag.
func GripperSheets(places []Place) []byte {
	var pages []*page
	for index, place := range places {
		line, column := index/placesPerRow%rowsPerPage, float64(index%placesPerRow)
		if index%(placesPerRow*rowsPerPage) == 0 {
			pages = append(pages, newPage("Place tags", pageLong, pageShort))
		}
		p, left, top := pages[len(pages)-1], margin+column*54, 16+float64(line)*31
		p.cutTag(left, top, place.Left, place.Name, leftHand)
		p.cutTag(left+22, top, place.Right, place.Name, rightHand)
	}
	return pdf(pages)
}

// pdf writes the pages as a PDF file: the catalog, the page tree, the font, then each page and its drawing.
func pdf(pages []*page) []byte {
	var kids strings.Builder
	objects := []string{"<< /Type /Catalog /Pages 2 0 R >>", "", "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold >>"}
	for _, p := range pages {
		number := len(objects) + 1
		fmt.Fprintf(&kids, "%d 0 R ", number)
		drawing := fmt.Sprintf("%.8f 0 0 %.8f 0 0 cm\n%s", 72/25.4, 72/25.4, p.String())
		objects = append(objects,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.4f %.4f] /Resources << /Font << /F 3 0 R >> >> /Contents %d 0 R >>",
				p.width*72/25.4, p.height*72/25.4, number+1),
			fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(drawing), drawing))
	}
	objects[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", kids.String(), len(pages))

	var file bytes.Buffer
	file.WriteString("%PDF-1.4\n")
	var offsets strings.Builder
	for i, object := range objects {
		fmt.Fprintf(&offsets, "%010d 00000 n \n", file.Len())
		fmt.Fprintf(&file, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	table := file.Len()
	fmt.Fprintf(&file, "xref\n0 %d\n0000000000 65535 f \n%strailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n",
		len(objects)+1, offsets.String(), len(objects)+1, table)
	return file.Bytes()
}
