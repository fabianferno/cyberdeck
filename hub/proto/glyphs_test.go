package proto

import "testing"

func TestAtlasMapping(t *testing.T) {
	for in, want := range map[string]string{
		"ls -la":   "ls -la",
		"◆ DECK":   "\x80 DECK",
		"─│┌┐└┘":   "\x92\x93\x94\x95\x96\x97",
		"═║╔╗╚╝":   "\x92\x93\x94\x95\x96\x97",
		"●!×✓○":    "\x82!\x85\x86\x83", // ASCII ! stays ASCII
		"“hi” – x": "\"hi\" - x",
		"日本":       "??",
		"\t\x1b":   "??",
	} {
		if got := string(AtlasString(in)); got != want {
			t.Errorf("AtlasString(%q) = %q, want %q", in, got, want)
		}
	}
	if GlyphHLine != 0x92 || GlyphFullBlock != 0x99 {
		t.Errorf("glyph numbering moved: HLine %#x, FullBlock %#x", GlyphHLine, GlyphFullBlock)
	}
}

func TestAtlasRuneRoundTrips(t *testing.T) {
	for _, r := range "AZ az~ ◆▶●○×✓✕△□▂▄▆Δ↑↓←→─│┌┐└┘▌█├┤┬┴┼░▒▓·…" {
		if got := AtlasRune(AtlasByte(r)); got != r {
			t.Errorf("AtlasRune(AtlasByte(%q)) = %q", r, got)
		}
	}
}
