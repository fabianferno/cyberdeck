package proto

import (
	"encoding/binary"
	"fmt"
)

// Cell is one grid cell: a font-atlas index and a packed attribute.
type Cell struct {
	Ch   uint8
	Attr uint8
}

// Attr packs fg (bits 0-3), bg (bits 4-6) and bold (bit 7). Only palette
// entries 0-7 can be a background.
func Attr(fg, bg uint8, bold bool) uint8 {
	return fg&0x0F | (bg&0x07)<<4 | boolByte(bold)<<7
}

// Diff run encoding (docs/PROTOCOL.md §4). A run never crosses a row.
//
//	row | col | n        | cells[n]   literal run, n = 1..127
//	row | col | n | 0x80 | cell       n copies of one cell
//	0xFF                              terminator
const (
	runsEnd    = 0xFF
	runRLE     = 0x80
	runMaxLen  = 0x7F
	rleMinimum = 4 // shortest repeat worth splitting a literal run for
)

type ScreenFull struct {
	Seq        uint16
	Cols, Rows uint8
	Cells      []Cell
}

type ScreenDiff struct {
	Seq     uint16
	BaseSeq uint16
	Runs    []byte // encoded runs including the terminator
}

func (m ScreenFull) AppendPayload(dst []byte) ([]byte, error) {
	if len(m.Cells) != int(m.Cols)*int(m.Rows) {
		return dst, fmt.Errorf("proto: %d cells for a %dx%d screen", len(m.Cells), m.Cols, m.Rows)
	}
	dst = binary.LittleEndian.AppendUint16(dst, m.Seq)
	dst = append(dst, m.Cols, m.Rows)
	for _, c := range m.Cells {
		dst = append(dst, c.Ch, c.Attr)
	}
	return dst, nil
}

func (m ScreenDiff) AppendPayload(dst []byte) ([]byte, error) {
	if err := walkRuns(m.Runs, nil); err != nil {
		return dst, err
	}
	dst = binary.LittleEndian.AppendUint16(dst, m.Seq)
	dst = binary.LittleEndian.AppendUint16(dst, m.BaseSeq)
	return append(dst, m.Runs...), nil
}

func (r *reader) screenFull() ScreenFull {
	m := ScreenFull{Seq: r.u16(), Cols: r.u8(), Rows: r.u8()}
	raw := r.take(int(m.Cols) * int(m.Rows) * 2)
	if len(raw) > 0 {
		m.Cells = make([]Cell, len(raw)/2)
		for i := range m.Cells {
			m.Cells[i] = Cell{raw[2*i], raw[2*i+1]}
		}
	}
	return m
}

func (r *reader) screenDiff() ScreenDiff {
	m := ScreenDiff{Seq: r.u16(), BaseSeq: r.u16()}
	m.Runs = append([]byte(nil), r.take(len(r.b))...)
	if walkRuns(m.Runs, nil) != nil {
		r.bad = true
	}
	return m
}

// walkRuns checks the structure of runs and calls visit for each run. cells
// holds n cells for a literal run, or one cell when rle is true.
func walkRuns(runs []byte, visit func(row, col, n int, rle bool, cells []byte) error) error {
	for {
		if len(runs) == 0 {
			return errMalformed // missing terminator
		}
		if runs[0] == runsEnd {
			if len(runs) != 1 {
				return errMalformed
			}
			return nil
		}
		if len(runs) < 3 {
			return errMalformed
		}
		row, col, n := int(runs[0]), int(runs[1]), int(runs[2]&runMaxLen)
		rle := runs[2]&runRLE != 0
		size := n * 2
		if rle {
			size = 2
		}
		if n == 0 || len(runs) < 3+size {
			return errMalformed
		}
		if visit != nil {
			if err := visit(row, col, n, rle, runs[3:3+size]); err != nil {
				return err
			}
		}
		runs = runs[3+size:]
	}
}

// ApplyRuns applies encoded diff runs to grid. A diff that is malformed or
// out of bounds is rejected before any cell is changed.
func ApplyRuns(grid []Cell, cols, rows int, runs []byte) error {
	if len(grid) != cols*rows {
		return fmt.Errorf("proto: grid has %d cells, want %dx%d", len(grid), cols, rows)
	}
	err := walkRuns(runs, func(row, col, n int, _ bool, _ []byte) error {
		if row >= rows || col+n > cols {
			return errMalformed
		}
		return nil
	})
	if err != nil {
		return err
	}
	return walkRuns(runs, func(row, col, n int, rle bool, cells []byte) error {
		dst := grid[row*cols+col:]
		for i := 0; i < n; i++ {
			if rle {
				dst[i] = Cell{cells[0], cells[1]}
			} else {
				dst[i] = Cell{cells[2*i], cells[2*i+1]}
			}
		}
		return nil
	})
}

// AppendDiffRuns appends the runs (with terminator) that turn old into next.
// cols must be at most 127.
func AppendDiffRuns(dst []byte, old, next []Cell, cols, rows int) []byte {
	for row := 0; row < rows; row++ {
		o, n := old[row*cols:(row+1)*cols], next[row*cols:(row+1)*cols]
		for col := 0; col < cols; {
			if o[col] == n[col] {
				col++
				continue
			}
			// Extend the changed span, bridging single unchanged cells: sending
			// one (2 bytes) is cheaper than a new run header (3 bytes).
			end := col + 1
			for end < cols && (o[end] != n[end] || (end+1 < cols && o[end+1] != n[end+1])) {
				end++
			}
			dst = appendSpan(dst, row, col, n[col:end])
			col = end
		}
	}
	return append(dst, runsEnd)
}

// appendSpan encodes cells starting at (row, col) as literal and RLE runs.
func appendSpan(dst []byte, row, col int, cells []Cell) []byte {
	litStart := 0
	flush := func(end int) {
		if end > litStart {
			dst = append(dst, uint8(row), uint8(col+litStart), uint8(end-litStart))
			for _, c := range cells[litStart:end] {
				dst = append(dst, c.Ch, c.Attr)
			}
		}
	}
	for i := 0; i < len(cells); {
		rep := 1
		for i+rep < len(cells) && cells[i+rep] == cells[i] {
			rep++
		}
		if rep >= rleMinimum {
			flush(i)
			dst = append(dst, uint8(row), uint8(col+i), uint8(rep)|runRLE, cells[i].Ch, cells[i].Attr)
			litStart = i + rep
		}
		i += rep
	}
	flush(len(cells))
	return dst
}
