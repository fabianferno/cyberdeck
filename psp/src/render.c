#include "render.h"

#include <string.h>

#include "font.h"

#define RGB(r, g, b) (0xFF000000u | (uint32_t)(b) << 16 | (uint32_t)(g) << 8 | (uint32_t)(r))

const uint32_t deck_palette[16] = {
    RGB(0x07, 0x0A, 0x09), /* bg */
    RGB(0xCF, 0xEF, 0xDF), /* fg */
    RGB(0x8F, 0xA8, 0x9B), /* dim */
    RGB(0x6F, 0x8F, 0x7F), /* faint */
    RGB(0x7C, 0xFF, 0xB2), /* accent */
    RGB(0xFF, 0xB5, 0x47), /* warn */
    RGB(0xFF, 0x7A, 0x7A), /* err */
    RGB(0x0F, 0x1D, 0x17), /* sel_bg */
    RGB(0x1F, 0x18, 0x08), /* warn_bg */
    RGB(0x1E, 0x2C, 0x26), /* border */
    RGB(0x6C, 0xA8, 0xFF), /* btn_x */
    RGB(0x3D, 0xDC, 0x97), /* btn_tri */
    RGB(0xF4, 0x8F, 0xD8), /* btn_sq */
    RGB(0x07, 0x0A, 0x09), /* ink */
    RGB(0xFF, 0xE2, 0xB0), /* warn_text */
    RGB(0xB7, 0x9A, 0x66), /* warn_label */
};

void render_init(deck_renderer *r)
{
    memset(r, 0, sizeof *r);
}

void render_cell(uint32_t *fb, int stride, int col, int row, uint8_t ch, uint8_t fg, uint8_t bg, int bold)
{
    const uint8_t *glyph = deck_font[ch];
    uint32_t f = deck_palette[fg & 15], b = deck_palette[bg & 15];
    uint32_t *p = fb + (row * 8) * stride + col * 8;
    for (int y = 0; y < 8; y++, p += stride) {
        unsigned bits = glyph[y];
        if (bold) bits |= bits << 1; /* bit 0 is the leftmost pixel: smear right */
        for (int x = 0; x < 8; x++) p[x] = (bits >> x) & 1 ? f : b;
    }
}

int render_frame(deck_renderer *r, uint32_t *fb, int stride, const deck_frame *f)
{
    int drawn = 0;
    for (int row = 0; row < DECK_GRID_ROWS; row++) {
        for (int col = 0; col < DECK_GRID_COLS; col++) {
            deck_cell c = f->cells[row][col];
            uint8_t bgf = f->bg_full[row][col];
            deck_cell *s = &r->shown.cells[row][col];
            if (r->valid && s->ch == c.ch && s->attr == c.attr && r->shown.bg_full[row][col] == bgf) continue;
            uint8_t bg = bgf ? (uint8_t)(bgf - 1) : DECK_ATTR_BG(c.attr);
            render_cell(fb, stride, col, row, c.ch, DECK_ATTR_FG(c.attr), bg, DECK_ATTR_BOLD(c.attr));
            *s = c;
            r->shown.bg_full[row][col] = bgf;
            drawn++;
        }
    }
    r->valid = 1;
    return drawn;
}
