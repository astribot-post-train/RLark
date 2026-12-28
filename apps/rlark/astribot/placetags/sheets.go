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
	pageWidth, pageHeight = 210.0, 297.0
	margin                = 15.0
	placesPerPage         = 6
	labelHeight           = 6.8 // the name and ID under a gripper tag, inside its cut outline
)

// page is the drawing of one A4 page, in millimeters from its top left corner.
type page struct{ bytes.Buffer }

func newPage(title string) *page {
	p := &page{}
	p.text(margin, 7, 8, title+"   AprilTag 36h11   PRINT AT 100%, NO FIT-TO-PAGE")
	p.rect(margin, 9.8, 50, 0.4, 0)
	p.text(margin+52, 10.8, 6.5, "50 mm: measure after printing")
	return p
}

// rect fills a rectangle with a gray, 0 black to 1 white.
func (p *page) rect(left, top, width, height, gray float64) {
	fmt.Fprintf(p, "%g g %.4f %.4f %.4f %.4f re f\n", gray, left, pageHeight-top-height, width, height)
}

// text writes on a baseline; its size is in points. The page's scale is millimeters, a point being 25.4/72 of one.
func (p *page) text(left, baseline, points float64, text string) {
	fmt.Fprintf(p, "0 g BT /F %.4f Tf %.4f %.4f Td (%s) Tj ET\n", points*25.4/72, left, pageHeight-baseline, text)
}

// tag draws the tag with the corner of its white margin (one cell wide) at left, top.
func (p *page) tag(left, top float64, tag Tag) {
	cell := float64(tag.SizeMM) / 8
	p.rect(left+cell, top+cell, 8*cell, 8*cell, 0)
	bits, _ := strconv.ParseUint(codes[tag.ID], 16, 64)
	for i := range 36 {
		if bits>>(35-i)&1 == 1 {
			p.rect(left+float64(2+i%6)*cell, top+float64(2+i/6)*cell, cell, cell, 1)
		}
	}
}

// cutTag draws the tag in a dashed cut outline that keeps its name with it, and returns the outline's width.
func (p *page) cutTag(left, top float64, tag Tag) float64 {
	width := float64(tag.SizeMM) * 10 / 8
	p.tag(left, top, tag)
	fmt.Fprintf(p, "0.6 G 0.15 w [1.4 1] 0 d %.4f %.4f %.4f %.4f re S\n", left, pageHeight-top-width-labelHeight, width, width+labelHeight)
	p.text(left+1, top+width+2.6, 7.5, tag.Name)
	p.text(left+1, top+width+5.4, 5.5, fmt.Sprintf("ID %d, %d mm", tag.ID, tag.SizeMM))
	return width
}

// DeskSheet is the one page that lies on the table while cameras are calibrated, wherever that is.
func DeskSheet() []byte {
	p := newPage("Desk sheet, the same everywhere: keep it whole")
	for id := range deskTags {
		p.tag(margin+float64(id%3)*65, 18+float64(id/3)*68, Tag{ID: id, SizeMM: deskMillimeter})
	}
	return pdf([]*page{p})
}

// GripperSheets has a line for each place: its left gripper's tags, then its right gripper's.
func GripperSheets(places []Place) []byte {
	var pages []*page
	for line, place := range places {
		if line%placesPerPage == 0 {
			pages = append(pages, newPage("Place tags: L left hand, R right hand"))
		}
		left, top := margin, 16+float64(line%placesPerPage)*44
		for _, hand := range [][]Tag{place.Left, place.Right} {
			for _, tag := range hand {
				left += pages[len(pages)-1].cutTag(left, top, tag) + 4
			}
			left += 6
		}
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
				pageWidth*72/25.4, pageHeight*72/25.4, number+1),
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
