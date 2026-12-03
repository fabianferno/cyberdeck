#include "kbd.h"

#include <string.h>

#include "font.h"
#include "ui.h"

static const char *const LAYERS[KB_LAYERS][3] = {
    {"qwertyuiop", "asdfghjkl-", "zxcvbnm|/."},
    {"QWERTYUIOP", "ASDFGHJKL_", "ZXCVBNM,;:"},
    {"1234567890", "!@#$%^&*()", "-_=+[]{};:"},
    {"'\"`~<>?\\|/", ",.;:!$&*()", "[]{}#%^@=+"},
};
static const char *const NEXT_LAYER_LABEL[KB_LAYERS] = {"ABC", "123", "#+=", "abc"};

/* Bottom row: key kind for each column; wide keys repeat. */
static const int BOTTOM[KBD_COLS] = {KB_TAB, KB_ESC, KB_CTRL_C, KB_UP, KB_SPACE, KB_SPACE, KB_SPACE,
                                     KB_LAYER, KB_ENTER, KB_ENTER};

static int key_start(int row, int col)
{
    if (row < 3) return col;
    while (col > 0 && BOTTOM[col - 1] == BOTTOM[col]) col--;
    return col;
}

static int key_end(int row, int col) /* one past the key's last column */
{
    if (row < 3) return col + 1;
    int c = key_start(row, col);
    while (c + 1 < KBD_COLS && BOTTOM[c + 1] == BOTTOM[col]) c++;
    return c + 1;
}

void kbd_init(deck_kbd *k) { memset(k, 0, sizeof *k); }

void kbd_move(deck_kbd *k, int dx, int dy)
{
    if (dx > 0) k->col = key_end(k->row, k->col) % KBD_COLS;
    if (dx < 0) k->col = key_start(k->row, (key_start(k->row, k->col) + KBD_COLS - 1) % KBD_COLS);
    if (dy) {
        k->row = (k->row + dy + KBD_ROWS) % KBD_ROWS;
        k->col = key_start(k->row, k->col);
    }
}

kb_key kbd_selected(const deck_kbd *k)
{
    kb_key key = {KB_CHAR, 0};
    if (k->row < 3) {
        key.ch = LAYERS[k->layer][k->row][k->col];
    } else {
        key.kind = BOTTOM[k->col];
        if (key.kind == KB_SPACE) key.kind = KB_CHAR, key.ch = ' ';
    }
    return key;
}

int kbd_find(char c, int *layer, int *row, int *col)
{
    if (c == ' ') {
        *layer = -1, *row = 3, *col = 4; /* SPACE: any layer */
        return 0;
    }
    for (int l = 0; l < KB_LAYERS; l++)
        for (int r = 0; r < 3; r++) {
            const char *p = strchr(LAYERS[l][r], c);
            if (p && c) {
                *layer = l, *row = r, *col = (int)(p - LAYERS[l][r]);
                return 0;
            }
        }
    return -1;
}

void kbd_next_layer(deck_kbd *k) { k->layer = (k->layer + 1) % KB_LAYERS; }

static void draw_key(deck_frame *f, int row, int col0, int width, const char *label, int selected, uint8_t fg)
{
    uint8_t attr = selected ? DECK_ATTR(PAL_INK, PAL_ACCENT, 1) : DECK_ATTR(fg, PAL_BG, 0);
    /* A key is a block of w - 1 cells; the last cell is the gap to the next. */
    int x = KBD_X0 + col0 * KBD_KEY_W, w = width * KBD_KEY_W - 1;
    ui_fill(f, x, row, w, attr);
    if (!selected) ui_bg(f, x, row, w, PAL_BORDER);
    int n = (int)strlen(label);
    ui_text(f, x + (w - n) / 2, row, label, attr);
}

void kbd_draw(const deck_kbd *k, deck_frame *f, int row0)
{
    char s[2] = {0, 0};
    for (int r = 0; r < 3; r++) {
        for (int c = 0; c < KBD_COLS; c++) {
            s[0] = LAYERS[k->layer][r][c];
            draw_key(f, row0 + r, c, 1, s, k->row == r && k->col == c, PAL_FG);
        }
    }
    static const char UP_LABEL[] = {(char)G_UP, 0};
    for (int c = 0; c < KBD_COLS; c = key_end(3, c)) {
        const char *label = "";
        switch (BOTTOM[c]) {
        case KB_TAB: label = "TAB"; break;
        case KB_ESC: label = "ESC"; break;
        case KB_CTRL_C: label = "^C"; break;
        case KB_UP: label = UP_LABEL; break;
        case KB_SPACE: label = "SPACE"; break;
        case KB_LAYER: label = NEXT_LAYER_LABEL[k->layer]; break;
        case KB_ENTER: label = "ENTER"; break;
        }
        draw_key(f, row0 + 3, c, key_end(3, c) - c, label, k->row == 3 && key_start(3, k->col) == c, PAL_DIM);
    }
}
