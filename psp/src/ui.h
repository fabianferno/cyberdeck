/* Builds a deck_frame: the locally drawn status bar (row 0) and hint bar
 * (row 33) around content rows from the hub (docs/UI.md). Text arguments are
 * font-atlas bytes (ASCII, plus "\x80"-style glyph escapes; see font.h).
 * Portable C99. */
#ifndef DECK_UI_H
#define DECK_UI_H

#include <stdint.h>

#include "render.h"
#include "screen.h"

#define UI_CONTENT_ROW 1   /* first content row */
#define UI_CONTENT_ROWS 32 /* rows 1-32 */

enum { TAB_AGENTS, TAB_TERM, TAB_CHAT, TAB_LOGS, TAB_COUNT };
enum { LINK_DOWN, LINK_CONNECTING, LINK_UP, LINK_LOST };

typedef struct {
    int tab;
    int link;            /* LINK_* */
    int rtt_ms;          /* < 0: unknown */
    int wifi_pct;        /* < 0: unknown */
    int battery_pct;     /* < 0: unknown */
    int hour, minute;    /* < 0: unknown */
    const char *path;    /* short context text, may be NULL */
    uint32_t delta_cells; /* TERM honesty meter: cells changed by the last frame */
    uint32_t kbps10;      /* TERM: link throughput in tenths of KB/s */
} ui_status;

void ui_clear(deck_frame *f);

/* Writes text at (col, row) with attr; stops at the right edge. Returns the
 * column after the text. */
int ui_text(deck_frame *f, int col, int row, const char *text, uint8_t attr);

/* Fills n cells of row with spaces in attr. */
void ui_fill(deck_frame *f, int col, int row, int n, uint8_t attr);

/* Sets a full-palette background (0-15) on n cells, for local views. */
void ui_bg(deck_frame *f, int col, int row, int n, uint8_t pal);

void ui_status_bar(deck_frame *f, const ui_status *st);

/* hints: atlas text for the left side; badge (may be NULL): right side, warn colour. */
void ui_hint_bar(deck_frame *f, const char *hints, const char *badge);

/* Copies the hub's grid into rows [row0, row0 + rows) and draws its cursor. */
void ui_blit_screen(deck_frame *f, const deck_screen *s, int row0, int rows);

#endif
