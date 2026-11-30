package proto

import "unicode/utf8"

// The font atlas (docs/UI.md, psp/src/font.c) holds printable ASCII at its
// own code and the UI glyphs at 0x80+. glyphs_gen.go and psp/src/font.c are
// generated together by tools/font/mkfont.py so the two sides agree.

// Unknown is sent for characters the atlas cannot show.
const Unknown = '?'

// AtlasByte maps one code point to a font-atlas index.
func AtlasByte(r rune) uint8 {
	if r >= 0x20 && r < 0x7F {
		return uint8(r)
	}
	if g, ok := glyphCodes[r]; ok {
		return g
	}
	if a, ok := asciiFallback[r]; ok {
		return a
	}
	return Unknown
}

// AtlasString converts UTF-8 text to atlas bytes, one per code point. The
// PSP never sees UTF-8.
func AtlasString(s string) []byte {
	out := make([]byte, 0, utf8.RuneCountInString(s))
	for _, r := range s {
		out = append(out, AtlasByte(r))
	}
	return out
}

// atlasRunes is the inverse of AtlasByte for display on a desktop terminal
// (deckcli): each atlas index back to one representative code point.
var atlasRunes = func() [256]rune {
	var t [256]rune
	for i := range t {
		t[i] = '?'
	}
	for c := 0x20; c < 0x7F; c++ {
		t[c] = rune(c)
	}
	for r, b := range glyphCodes {
		// Several code points share a glyph (─ ━ ═); keep the lowest, which
		// is the light single-line form in each group.
		if t[b] == '?' || r < t[b] {
			t[b] = r
		}
	}
	t[GlyphWait] = '!'
	return t
}()

// AtlasRune maps a font-atlas index back to a code point.
func AtlasRune(b uint8) rune { return atlasRunes[b] }
