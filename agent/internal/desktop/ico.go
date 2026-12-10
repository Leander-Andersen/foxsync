package desktop

import (
	"bytes"
	"encoding/binary"
	"image/png"
)

// PNGToICO wraps a PNG in an .ico container (one image; Windows Vista and later read PNG data inside .ico).
// The Windows tray library only accepts .ico. Input that is not a PNG is returned unchanged.
func PNGToICO(p []byte) []byte {
	cfg, err := png.DecodeConfig(bytes.NewReader(p))
	if err != nil {
		return p
	}
	dim := func(n int) byte {
		if n >= 256 {
			return 0 // 0 means 256
		}
		return byte(n)
	}
	var b bytes.Buffer
	_ = binary.Write(&b, binary.LittleEndian, []uint16{0, 1, 1}) // reserved, type icon, one image
	b.Write([]byte{dim(cfg.Width), dim(cfg.Height), 0, 0})       // width, height, palette, reserved
	_ = binary.Write(&b, binary.LittleEndian, []uint16{1, 32})   // planes, bits per pixel
	_ = binary.Write(&b, binary.LittleEndian, []uint32{uint32(len(p)), 22})
	b.Write(p)
	return b.Bytes()
}
