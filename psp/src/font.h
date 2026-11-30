/* 8x8 font atlas: ASCII 0x20-0x7E plus the UI glyphs at 0x80+ (docs/UI.md).
 * Generated with hub/proto/glyphs_gen.go from tools/font/mkfont.py. */
#ifndef DECK_FONT_H
#define DECK_FONT_H

#include <stdint.h>

extern const uint8_t deck_font[256][8];

enum {
    G_DIAMOND = 0x80, G_PLAY, G_RUN, G_IDLE, G_WAIT, G_FAIL, G_DONE, G_CROSS, G_TRIANGLE, G_SQUARE,
    G_BLOCK1, G_BLOCK2, G_BLOCK3, G_DELTA, G_UP, G_DOWN, G_LEFT, G_RIGHT, G_HLINE, G_VLINE,
    G_CORNER_TL, G_CORNER_TR, G_CORNER_BL, G_CORNER_BR, G_HALF_BLOCK, G_FULL_BLOCK,
};

#endif
