#include "ui.h"

#include <stdio.h>
#include <string.h>

#include "font.h"

#define A(fg, bg) DECK_ATTR(fg, bg, 0)

void ui_clear(deck_frame *f)
{
    for (int r = 0; r < DECK_GRID_ROWS; r++)
        for (int c = 0; c < DECK_GRID_COLS; c++) {
            f->cells[r][c].ch = ' ';
            f->cells[r][c].attr = A(PAL_FG, PAL_BG);
            f->bg_full[r][c] = 0;
        }
}

int ui_text(deck_frame *f, int col, int row, const char *text, uint8_t attr)
{
    if (row < 0 || row >= DECK_GRID_ROWS) return col;
    for (; *text && col < DECK_GRID_COLS; text++, col++) {
        if (col < 0) continue;
        f->cells[row][col].ch = (uint8_t)*text;
        f->cells[row][col].attr = attr;
    }
    return col;
}

void ui_fill(deck_frame *f, int col, int row, int n, uint8_t attr)
{
    for (int i = 0; i < n && col + i < DECK_GRID_COLS; i++) {
        f->cells[row][col + i].ch = ' ';
        f->cells[row][col + i].attr = attr;
    }
}

void ui_bg(deck_frame *f, int col, int row, int n, uint8_t pal)
{
    for (int i = 0; i < n && col + i < DECK_GRID_COLS; i++) f->bg_full[row][col + i] = (uint8_t)(pal + 1);
}

static const char *const TAB_NAMES[TAB_COUNT] = {"AGENTS", "TERM", "CHAT", "LOGS"};

void ui_status_bar(deck_frame *f, const ui_status *st)
{
    char right[64];
    const int row = 0;
    ui_fill(f, 0, row, DECK_GRID_COLS, A(PAL_FG, PAL_SEL_BG));
    int col = ui_text(f, 0, row, "\x80 DECK", DECK_ATTR(PAL_ACCENT, PAL_SEL_BG, 1));
    col++;
    for (int t = 0; t < TAB_COUNT; t++) {
        int active = t == st->tab;
        col = ui_text(f, col, row, TAB_NAMES[t], active ? A(PAL_INK, PAL_ACCENT) : A(PAL_FAINT, PAL_SEL_BG));
        col++;
    }

    /* Right side: pieces in display order, admitted by priority until the
     * row is full (link state first, the clock last). */
    enum { P_LINK, P_DELTA, P_KBS, P_WIFI, P_BAT, P_CLOCK, P_N };
    static const int priority[P_N] = {P_LINK, P_DELTA, P_KBS, P_BAT, P_WIFI, P_CLOCK};
    char piece[P_N][24];
    memset(piece, 0, sizeof piece);
    if (st->link == LINK_LOST) snprintf(piece[P_LINK], sizeof piece[0], "LINK LOST \xa2 retrying");
    else if (st->link == LINK_CONNECTING) snprintf(piece[P_LINK], sizeof piece[0], "CONNECTING");
    else if (st->link == LINK_DOWN) snprintf(piece[P_LINK], sizeof piece[0], "OFFLINE");
    else if (st->rtt_ms >= 0) snprintf(piece[P_LINK], sizeof piece[0], "E2E %dms", st->rtt_ms > 9999 ? 9999 : st->rtt_ms);
    else snprintf(piece[P_LINK], sizeof piece[0], "E2E");
    if (st->link == LINK_UP && st->tab == TAB_TERM) {
        snprintf(piece[P_DELTA], sizeof piece[0], "\x8d%u", (unsigned)(st->delta_cells > 9999 ? 9999 : st->delta_cells));
        snprintf(piece[P_KBS], sizeof piece[0], "%u.%uK/s", (unsigned)(st->kbps10 / 10 % 1000), (unsigned)(st->kbps10 % 10));
    }
    if (st->wifi_pct >= 0) snprintf(piece[P_WIFI], sizeof piece[0], "W%d", st->wifi_pct > 99 ? 99 : st->wifi_pct);
    if (st->battery_pct >= 0) snprintf(piece[P_BAT], sizeof piece[0], "B%d", st->battery_pct > 99 ? 99 : st->battery_pct);
    if (st->hour >= 0) snprintf(piece[P_CLOCK], sizeof piece[0], "%02d:%02d", st->hour % 24, st->minute % 60);

    int room = DECK_GRID_COLS - col - 1, used = 0, keep[P_N] = {0};
    for (int i = 0; i < P_N; i++) {
        int k = priority[i], n = (int)strlen(piece[k]);
        if (n && used + n + (used ? 1 : 0) <= room) {
            keep[k] = 1;
            used += n + (used ? 1 : 0);
        }
    }
    right[0] = 0;
    for (int k = 0; k < P_N; k++) {
        if (!keep[k]) continue;
        if (right[0]) strcat(right, " ");
        strcat(right, piece[k]);
    }
    int rlen = (int)strlen(right);
    int rcol = DECK_GRID_COLS - rlen;
    uint8_t rattr = st->link == LINK_UP ? A(PAL_DIM, PAL_SEL_BG) : A(PAL_WARN, PAL_SEL_BG);
    if (st->path && col < rcol - 2) {
        /* the path gets whatever room is left, truncated with an ellipsis */
        int room = rcol - 1 - col;
        int n = (int)strlen(st->path);
        if (n <= room) {
            ui_text(f, col, row, st->path, A(PAL_FAINT, PAL_SEL_BG));
        } else if (room > 1) {
            for (int i = 0; i < room - 1; i++) {
                f->cells[row][col + i].ch = (uint8_t)st->path[i];
                f->cells[row][col + i].attr = A(PAL_FAINT, PAL_SEL_BG);
            }
            f->cells[row][col + room - 1].ch = 0xa3; /* ellipsis */
            f->cells[row][col + room - 1].attr = A(PAL_FAINT, PAL_SEL_BG);
        }
    }
    if (rcol > col) ui_text(f, rcol, row, right, rattr);
}

void ui_hint_bar(deck_frame *f, const char *hints, const char *badge)
{
    const int row = DECK_GRID_ROWS - 1;
    ui_fill(f, 0, row, DECK_GRID_COLS, A(PAL_DIM, PAL_SEL_BG));
    int col = 0, end = DECK_GRID_COLS;
    if (badge) end = DECK_GRID_COLS - (int)strlen(badge) - 3; /* the badge wins over long hints */
    /* Colour the button glyphs like the real buttons. */
    for (const char *p = hints; *p && col < end; p++, col++) {
        uint8_t ch = (uint8_t)*p, fg = PAL_DIM;
        if (ch == G_CROSS) fg = PAL_BTN_X;
        else if (ch == G_TRIANGLE) fg = PAL_BTN_TRI;
        else if (ch == G_SQUARE) fg = PAL_BTN_SQ;
        else if (ch == G_IDLE) fg = PAL_ERR; /* circle button */
        f->cells[row][col].ch = ch;
        f->cells[row][col].attr = A(fg, PAL_SEL_BG);
    }
    if (badge) {
        int n = (int)strlen(badge);
        int bcol = DECK_GRID_COLS - n - 2;
        if (bcol >= 0) {
            ui_fill(f, bcol, row, n + 2, A(PAL_INK, PAL_WARN));
            ui_text(f, bcol + 1, row, badge, DECK_ATTR(PAL_INK, PAL_WARN, 1));
        }
    }
}

void ui_blit_screen(deck_frame *f, const deck_screen *s, int row0, int rows)
{
    for (int r = 0; r < rows && row0 + r < DECK_GRID_ROWS; r++) {
        for (int c = 0; c < DECK_GRID_COLS; c++) {
            deck_cell cell = {' ', A(PAL_FG, PAL_BG)};
            if (r < s->rows && c < s->cols) cell = s->cells[r * DECK_GRID_COLS + c];
            f->cells[row0 + r][c] = cell;
            f->bg_full[row0 + r][c] = 0;
        }
    }
    if (s->cur_visible && s->cur_row < rows && s->cur_col < DECK_GRID_COLS && s->cur_row < s->rows) {
        deck_cell *c = &f->cells[row0 + s->cur_row][s->cur_col];
        c->attr = DECK_ATTR(PAL_INK, PAL_ACCENT, 0);
    }
}
