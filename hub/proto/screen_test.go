package proto

import (
	"encoding/hex"
	"math/rand"
	"reflect"
	"testing"
)

func blank(cols, rows int) []Cell {
	g := make([]Cell, cols*rows)
	for i := range g {
		g[i] = Cell{' ', 0x01}
	}
	return g
}

func TestAttrPacksFgBgBold(t *testing.T) {
	// fg bits 0-3, bg bits 4-6, bold bit 7
	if got := Attr(4, 7, true); got != 0xF4 {
		t.Errorf("Attr(4,7,bold) = %#02x, want 0xf4", got)
	}
	if got := Attr(15, 0, false); got != 0x0F {
		t.Errorf("Attr(15,0) = %#02x, want 0x0f", got)
	}
}

func TestApplyLiteralAndRLERuns(t *testing.T) {
	grid := blank(8, 3)
	// row 1 col 2: literal "Hi"; row 2 col 0: 5 copies of '#'; terminator
	runs := mustHex("010202" + "4804" + "6904" + "020085" + "2305" + "ff")
	if err := ApplyRuns(grid, 8, 3, runs); err != nil {
		t.Fatal(err)
	}
	want := blank(8, 3)
	want[1*8+2], want[1*8+3] = Cell{'H', 4}, Cell{'i', 4}
	for c := 0; c < 5; c++ {
		want[2*8+c] = Cell{'#', 5}
	}
	if !reflect.DeepEqual(grid, want) {
		t.Errorf("grid after apply:\n%v\nwant\n%v", grid, want)
	}
}

func TestApplyRejectsBadRunsWithoutTouchingGrid(t *testing.T) {
	bad := map[string]string{
		"no terminator":      "010202" + "4804" + "6904",
		"row out of range":   "030001" + "4804" + "ff",
		"col out of range":   "000801" + "4804" + "ff",
		"run past row end":   "000702" + "4804" + "6904" + "ff",
		"rle past row end":   "000485" + "2305" + "ff",
		"zero-length run":    "000000" + "ff",
		"zero-length rle":    "000080" + "2305" + "ff",
		"truncated literal":  "000002" + "4804" + "69",
		"truncated rle":      "000082" + "23",
		"bytes after end":    "ff" + "00",
		"empty":              "",
		"truncated header":   "0000",
		"good run then junk": "000001" + "4804" + "0900014804" + "ff",
	}
	for name, h := range bad {
		grid := blank(8, 3)
		if err := ApplyRuns(grid, 8, 3, mustHex(h)); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if !reflect.DeepEqual(grid, blank(8, 3)) {
			t.Errorf("%s: grid modified by a rejected diff", name)
		}
	}
}

func TestDiffOfIdenticalGridsIsJustTheTerminator(t *testing.T) {
	g := blank(60, 34)
	if got := AppendDiffRuns(nil, g, g, 60, 34); hex.EncodeToString(got) != "ff" {
		t.Errorf("diff = %x, want ff", got)
	}
}

func TestDiffOfOneCellIsOneLiteralRun(t *testing.T) {
	old, next := blank(60, 34), blank(60, 34)
	next[10*60+7] = Cell{'x', 4}
	want := "0a0701" + "7804" + "ff"
	if got := AppendDiffRuns(nil, old, next, 60, 34); hex.EncodeToString(got) != want {
		t.Errorf("diff = %x, want %s", got, want)
	}
}

func TestDiffUsesRLEForRepeatedCells(t *testing.T) {
	old, next := blank(60, 34), blank(60, 34)
	for c := 0; c < 60; c++ {
		next[5*60+c] = Cell{0x92, 9} // a full-width separator line
	}
	want := "0500bc" + "9209" + "ff" // n = 60 | 0x80
	if got := AppendDiffRuns(nil, old, next, 60, 34); hex.EncodeToString(got) != want {
		t.Errorf("diff = %x, want %s", got, want)
	}
}

func TestDiffBridgesSingleUnchangedCell(t *testing.T) {
	// "a.b" where '.' is unchanged: one 3-cell run (9 bytes) beats two runs (10 bytes).
	old, next := blank(8, 1), blank(8, 1)
	next[1], next[3] = Cell{'a', 1}, Cell{'b', 1}
	want := "000103" + "6101" + "2001" + "6201" + "ff"
	if got := AppendDiffRuns(nil, old, next, 8, 1); hex.EncodeToString(got) != want {
		t.Errorf("diff = %x, want %s", got, want)
	}
}

func TestDiffThenApplyReproducesTargetGrid(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	const cols, rows = 60, 34
	for i := 0; i < 300; i++ {
		old, next := make([]Cell, cols*rows), make([]Cell, cols*rows)
		// few distinct cells so both long repeats and unchanged stretches occur
		variety := 1 + rng.Intn(4)
		for j := range old {
			old[j] = Cell{byte('a' + rng.Intn(variety)), 1}
			next[j] = old[j]
		}
		for k, n := 0, rng.Intn(40); k < n; k++ {
			start, length := rng.Intn(cols*rows), 1+rng.Intn(90)
			fill := Cell{byte('a' + rng.Intn(variety)), byte(rng.Intn(3))}
			for j := start; j < start+length && j < len(next); j++ {
				if rng.Intn(4) > 0 {
					next[j] = fill
				} else {
					next[j] = Cell{byte(rng.Intn(256)), byte(rng.Intn(256))}
				}
			}
		}
		runs := AppendDiffRuns(nil, old, next, cols, rows)
		got := append([]Cell(nil), old...)
		if err := ApplyRuns(got, cols, rows, runs); err != nil {
			t.Fatalf("iteration %d: encoder produced an invalid diff: %v", i, err)
		}
		if !reflect.DeepEqual(got, next) {
			t.Fatalf("iteration %d: applying the diff did not reproduce the target", i)
		}
		if len(runs) > 1+rows*3+cols*rows*2 {
			t.Fatalf("iteration %d: diff is %d bytes, larger than a literal row-by-row encoding", i, len(runs))
		}
	}
}
