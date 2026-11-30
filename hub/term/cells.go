package term

import (
	"github.com/hinshun/vt10x"

	"github.com/fabianferno/cyberdeck/hub/proto"
)

// Palette indices (docs/UI.md).
const (
	palBg, palFg, palDim, palFaint, palAccent, palWarn, palErr, palSelBg = 0, 1, 2, 3, 4, 5, 6, 7
	palBtnX, palBtnTri, palBtnSq                                         = 10, 11, 12
)

// vt10x glyph mode bits (unexported in the library; values from state.go of
// the pinned version, checked by TestGlyphModeBits).
const (
	vtReverse = 1 << 0
	vtBold    = 1 << 2
)

// ANSI colour (0-15) -> palette index for text. The 16 ANSI colours collapse
// onto the deck's phosphor palette; black text would vanish, so it is faint.
var fgFromANSI = [16]uint8{
	palFaint, palErr, palAccent, palWarn, palBtnX, palBtnSq, palBtnTri, palFg, // normal
	palDim, palErr, palAccent, palWarn, palBtnX, palBtnSq, palBtnTri, palFg, // bright
}

// ANSI colour -> palette index for a background; only entries 0-7 are allowed.
var bgFromANSI = [16]uint8{
	palBg, palErr, palAccent, palWarn, palSelBg, palSelBg, palSelBg, palFg,
	palFaint, palErr, palAccent, palWarn, palSelBg, palSelBg, palSelBg, palFg,
}

// ansi16 reduces a vt10x colour to one of the 16 ANSI colours, or -1 for the
// default colour.
func ansi16(c vt10x.Color) int {
	switch {
	case c >= vt10x.DefaultFG: // DefaultFG, DefaultBG, DefaultCursor
		return -1
	case c < 16:
		return int(c)
	case c < 232: // 6x6x6 cube
		v := int(c) - 16
		r, g, b := v/36, v/6%6, v%6
		return rgbTo16(r*51, g*51, b*51)
	case c < 256: // grey ramp
		l := 8 + (int(c)-232)*10
		return rgbTo16(l, l, l)
	default: // 24-bit 0xRRGGBB
		return rgbTo16(int(c>>16&0xFF), int(c>>8&0xFF), int(c&0xFF))
	}
}

// rgbTo16 picks the nearest ANSI colour by channel thresholds.
func rgbTo16(r, g, b int) int {
	hi := max(r, g, b)
	if hi < 60 {
		return 0
	}
	idx := 0
	if r > hi/2 {
		idx |= 1
	}
	if g > hi/2 {
		idx |= 2
	}
	if b > hi/2 {
		idx |= 4
	}
	if idx == 7 && hi < 160 {
		return 8 // grey
	}
	if hi > 200 && idx != 7 {
		idx += 8
	}
	return idx
}

func cellFromGlyph(g vt10x.Glyph) proto.Cell {
	ch := uint8(' ')
	if g.Char != 0 {
		ch = proto.AtlasByte(g.Char)
	}
	fg, bg := uint8(palFg), uint8(palBg)
	if i := ansi16(g.FG); i >= 0 {
		fg = fgFromANSI[i]
	}
	if i := ansi16(g.BG); i >= 0 {
		bg = bgFromANSI[i]
	}
	if g.Mode&vtReverse != 0 {
		// Text takes the background's colour and vice versa; the new
		// background must still be one of the first 8 entries.
		fg, bg = bg, fg
		if bg > 7 {
			bg = palFg
		}
	}
	return proto.Cell{Ch: ch, Attr: proto.Attr(fg, bg, g.Mode&vtBold != 0)}
}
