package videorelay

import (
	"encoding/binary"
	"fmt"
	"io"
)

const (
	largestBox = 8 << 20
	idrSlice   = 5 // the H.264 NAL type of a keyframe's picture
)

// readMP4 cuts a fragmented MP4 into what one message holds: the header (ftyp and moov), then for each frame its moof
// and mdat. It returns when the source ends.
func readMP4(source io.Reader, header func([]byte), next func(data []byte, key bool)) error {
	var pending []byte
	for {
		head := make([]byte, 8)
		if _, err := io.ReadFull(source, head); err != nil {
			return err
		}
		size, kind := binary.BigEndian.Uint32(head), string(head[4:])
		if size < 8 || size > largestBox {
			return fmt.Errorf("an MP4 box %q of %d bytes", kind, size)
		}
		body := make([]byte, size-8)
		if _, err := io.ReadFull(source, body); err != nil {
			return err
		}
		pending = append(append(pending, head...), body...)
		switch kind {
		case "moov":
			header(pending)
			pending = nil
		case "mdat":
			next(pending, hasKeyframe(body))
			pending = nil
		}
	}
}

// hasKeyframe looks through an mdat's NAL units, each behind its length in four bytes.
func hasKeyframe(units []byte) bool {
	for len(units) > 4 {
		if units[4]&31 == idrSlice {
			return true
		}
		units = units[min(uint64(len(units)), 4+uint64(binary.BigEndian.Uint32(units))):]
	}
	return false
}
