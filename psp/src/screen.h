/* Cell grid state: applies SCREEN_FULL / SCREEN_DIFF / CURSOR from the hub
 * (docs/PROTOCOL.md §4). Portable C99, no allocation; tested on the host
 * against test-vectors/ and drawn by the PSP renderer. */
#ifndef DECK_SCREEN_H
#define DECK_SCREEN_H

#include <stddef.h>
#include <stdint.h>

#define DECK_GRID_COLS 60
#define DECK_GRID_ROWS 34

typedef struct {
    uint8_t ch;   /* font atlas index */
    uint8_t attr; /* fg bits 0-3, bg bits 4-6, bold bit 7 */
} deck_cell;

#define DECK_ATTR(fg, bg, bold) ((uint8_t)(((fg) & 0x0F) | ((bg) & 0x07) << 4 | ((bold) ? 0x80 : 0)))
#define DECK_ATTR_FG(a) ((a) & 0x0F)
#define DECK_ATTR_BG(a) (((a) >> 4) & 0x07)
#define DECK_ATTR_BOLD(a) (((a) >> 7) & 1)

typedef struct {
    uint8_t cols, rows; /* size of the hub's view, at most 60x34 */
    uint16_t seq;       /* seq of the state held, valid only if have_seq */
    int have_seq;
    uint8_t cur_col, cur_row, cur_visible;
    uint32_t changed;                  /* cells changed by the last full/diff (the UI's Δ meter) */
    uint8_t dirty_rows[DECK_GRID_ROWS]; /* set when a row changed; the renderer clears them */
    deck_cell cells[DECK_GRID_COLS * DECK_GRID_ROWS];
} deck_screen;

enum {
    SCREEN_OK = 0,
    SCREEN_BAD = -1,      /* malformed: protocol error, screen untouched */
    SCREEN_RESYNC = 1,    /* diff against a seq we do not hold: dropped, screen untouched */
};

/* Blank grid of cols x rows (spaces in attr), no seq. */
void screen_init(deck_screen *s, uint8_t cols, uint8_t rows, uint8_t attr);

/* SCREEN_FULL payload: seq u16 | cols u8 | rows u8 | cells. */
int screen_apply_full(deck_screen *s, const uint8_t *payload, size_t len);

/* SCREEN_DIFF payload: seq u16 | base_seq u16 | runs. Returns SCREEN_RESYNC
 * when base_seq is not the held seq; the caller then ACKs s->seq so the hub
 * knows to send SCREEN_FULL. */
int screen_apply_diff(deck_screen *s, const uint8_t *payload, size_t len);

/* Applies encoded runs (with terminator) to the grid. Every run is validated
 * before any cell is changed. */
int screen_apply_runs(deck_screen *s, const uint8_t *runs, size_t len);

/* CURSOR payload: col u8 | row u8 | visible u8. */
int screen_apply_cursor(deck_screen *s, const uint8_t *payload, size_t len);

#endif
