#include "screen.h"

#include <string.h>

#define RUNS_END 0xFF
#define RUN_RLE 0x80
#define RUN_LEN 0x7F

static void mark_all_dirty(deck_screen *s) { memset(s->dirty_rows, 1, sizeof s->dirty_rows); }

void screen_init(deck_screen *s, uint8_t cols, uint8_t rows, uint8_t attr)
{
    memset(s, 0, sizeof *s);
    if (cols > DECK_GRID_COLS) cols = DECK_GRID_COLS;
    if (rows > DECK_GRID_ROWS) rows = DECK_GRID_ROWS;
    s->cols = cols;
    s->rows = rows;
    for (int i = 0; i < DECK_GRID_COLS * DECK_GRID_ROWS; i++) {
        s->cells[i].ch = ' ';
        s->cells[i].attr = attr;
    }
    mark_all_dirty(s);
}

int screen_apply_full(deck_screen *s, const uint8_t *p, size_t len)
{
    if (len < 4) return SCREEN_BAD;
    uint16_t seq = (uint16_t)(p[0] | p[1] << 8);
    uint8_t cols = p[2], rows = p[3];
    if (cols == 0 || rows == 0 || cols > DECK_GRID_COLS || rows > DECK_GRID_ROWS) return SCREEN_BAD;
    if (len != 4 + (size_t)cols * rows * 2) return SCREEN_BAD;
    const uint8_t *c = p + 4;
    uint32_t changed = 0;
    for (int r = 0; r < rows; r++) {
        deck_cell *dst = s->cells + r * DECK_GRID_COLS;
        for (int i = 0; i < cols; i++, c += 2) {
            if (dst[i].ch != c[0] || dst[i].attr != c[1]) changed++;
            dst[i].ch = c[0];
            dst[i].attr = c[1];
        }
    }
    if (cols != s->cols || rows != s->rows) changed = (uint32_t)cols * rows;
    s->cols = cols;
    s->rows = rows;
    s->seq = seq;
    s->have_seq = 1;
    s->changed = changed;
    mark_all_dirty(s);
    return SCREEN_OK;
}

/* Walks runs; with apply = 0 only validates. */
static int walk_runs(deck_screen *s, const uint8_t *runs, size_t len, int apply)
{
    size_t i = 0;
    for (;;) {
        if (i >= len) return SCREEN_BAD; /* missing terminator */
        if (runs[i] == RUNS_END) return i + 1 == len ? SCREEN_OK : SCREEN_BAD;
        if (len - i < 3) return SCREEN_BAD;
        uint8_t row = runs[i], col = runs[i + 1], n = runs[i + 2] & RUN_LEN;
        int rle = (runs[i + 2] & RUN_RLE) != 0;
        size_t size = rle ? 2 : (size_t)n * 2;
        if (n == 0 || len - i - 3 < size) return SCREEN_BAD;
        if (row >= s->rows || (unsigned)col + n > s->cols) return SCREEN_BAD;
        if (apply) {
            const uint8_t *c = runs + i + 3;
            deck_cell *dst = s->cells + row * DECK_GRID_COLS + col;
            for (int k = 0; k < n; k++) {
                const uint8_t *src = rle ? c : c + 2 * k;
                if (dst[k].ch != src[0] || dst[k].attr != src[1]) s->changed++;
                dst[k].ch = src[0];
                dst[k].attr = src[1];
            }
            s->dirty_rows[row] = 1;
        }
        i += 3 + size;
    }
}

int screen_apply_runs(deck_screen *s, const uint8_t *runs, size_t len)
{
    int rc = walk_runs(s, runs, len, 0);
    if (rc != SCREEN_OK) return rc;
    s->changed = 0;
    return walk_runs(s, runs, len, 1);
}

int screen_apply_diff(deck_screen *s, const uint8_t *p, size_t len)
{
    if (len < 5) return SCREEN_BAD;
    uint16_t seq = (uint16_t)(p[0] | p[1] << 8), base = (uint16_t)(p[2] | p[3] << 8);
    /* Validate structure first so a malformed diff is always a protocol error,
     * whatever its base. */
    int rc = walk_runs(s, p + 4, len - 4, 0);
    if (rc != SCREEN_OK) return rc;
    if (!s->have_seq || base != s->seq) return SCREEN_RESYNC;
    s->changed = 0;
    walk_runs(s, p + 4, len - 4, 1);
    s->seq = seq;
    return SCREEN_OK;
}

int screen_apply_cursor(deck_screen *s, const uint8_t *p, size_t len)
{
    if (len != 3) return SCREEN_BAD;
    if (s->cur_row < DECK_GRID_ROWS) s->dirty_rows[s->cur_row] = 1;
    s->cur_col = p[0];
    s->cur_row = p[1];
    s->cur_visible = p[2] != 0;
    if (s->cur_row < DECK_GRID_ROWS) s->dirty_rows[s->cur_row] = 1;
    return SCREEN_OK;
}
