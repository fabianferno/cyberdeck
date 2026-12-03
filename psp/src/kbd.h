/* On-screen d-pad keyboard (docs/UI.md): 10 columns x 4 rows.
 *
 *   q w e r t y u i o p
 *   a s d f g h j k l -
 *   z x c v b n m | / .
 *   TAB ESC ^C UP [SPACE x3] 123 [ENTER x2]
 *
 * The layer key cycles abc -> ABC -> 123 -> sym, which between them reach
 * every printable ASCII character. Portable C99. */
#ifndef DECK_KBD_H
#define DECK_KBD_H

#include "render.h"

enum { KB_CHAR, KB_TAB, KB_ESC, KB_CTRL_C, KB_UP, KB_SPACE, KB_LAYER, KB_ENTER };
enum { KB_ABC, KB_UPPER, KB_NUM, KB_SYM, KB_LAYERS };

#define KBD_ROWS 4
#define KBD_COLS 10
#define KBD_KEY_W 4 /* cells per key column */
#define KBD_X0 10   /* first column: the 40-column keyboard is centred */

typedef struct {
    int kind; /* KB_* */
    char ch;  /* for KB_CHAR */
} kb_key;

typedef struct {
    int row, col; /* selection; col is the key's first column */
    int layer;
} deck_kbd;

void kbd_init(deck_kbd *k);
void kbd_move(deck_kbd *k, int dx, int dy);
kb_key kbd_selected(const deck_kbd *k);
/* Advances to the next layer. */
void kbd_next_layer(deck_kbd *k);
/* Where a printable character lives: 0 and its layer/row/col, or -1. */
int kbd_find(char c, int *layer, int *row, int *col);
/* Draws the keyboard in rows row0 .. row0+3. */
void kbd_draw(const deck_kbd *k, deck_frame *f, int row0);

#endif
