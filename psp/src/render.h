/* Cell-grid renderer: draws 8x8 cells into a 32-bit framebuffer (PSP layout:
 * 480x272 visible, 512-pixel stride, ABGR8888). Only cells that differ from
 * the last drawn state are redrawn. Portable C99, no allocation; the host
 * test renders into memory and writes a preview image. */
#ifndef DECK_RENDER_H
#define DECK_RENDER_H

#include <stdint.h>

#include "screen.h"

#define FB_WIDTH 480
#define FB_HEIGHT 272
#define FB_STRIDE 512

/* Palette from docs/UI.md, as PSP pixels (0xAABBGGRR). */
enum {
    PAL_BG, PAL_FG, PAL_DIM, PAL_FAINT, PAL_ACCENT, PAL_WARN, PAL_ERR, PAL_SEL_BG,
    PAL_WARN_BG, PAL_BORDER, PAL_BTN_X, PAL_BTN_TRI, PAL_BTN_SQ, PAL_INK, PAL_WARN_TEXT, PAL_WARN_LABEL,
};
extern const uint32_t deck_palette[16];

/* A full-screen grid as drawn: 60x34 cells, row-major. bg_full lets locally
 * drawn views use palette 8-15 as background (hub cells only have 3 bits). */
typedef struct {
    deck_cell cells[DECK_GRID_ROWS][DECK_GRID_COLS];
    uint8_t bg_full[DECK_GRID_ROWS][DECK_GRID_COLS]; /* 0 = use the attr's bg; else palette index + 1 */
} deck_frame;

typedef struct {
    deck_frame shown; /* what the framebuffer holds */
    int valid;        /* 0 forces a full redraw */
} deck_renderer;

void render_init(deck_renderer *r);

/* Draws the cells of f that differ from what is shown. Returns cells drawn. */
int render_frame(deck_renderer *r, uint32_t *fb, int stride, const deck_frame *f);

/* Draws one cell (exposed for tests). bg is a palette index 0-15. */
void render_cell(uint32_t *fb, int stride, int col, int row, uint8_t ch, uint8_t fg, uint8_t bg, int bold);

#endif
