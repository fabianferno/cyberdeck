#include "lineedit.h"

#include <string.h>

void line_init(deck_line *l)
{
    memset(l, 0, sizeof *l);
    l->hist_pos = -1;
}

int line_insert(deck_line *l, char c)
{
    if (l->len >= DECK_MAX_INPUT_LINE) return -1;
    memmove(l->buf + l->cur + 1, l->buf + l->cur, (size_t)(l->len - l->cur));
    l->buf[l->cur++] = c;
    l->buf[++l->len] = 0;
    return 0;
}

void line_backspace(deck_line *l)
{
    if (l->cur == 0) return;
    memmove(l->buf + l->cur - 1, l->buf + l->cur, (size_t)(l->len - l->cur));
    l->cur--;
    l->buf[--l->len] = 0;
}

void line_left(deck_line *l)
{
    if (l->cur > 0) l->cur--;
}

void line_right(deck_line *l)
{
    if (l->cur < l->len) l->cur++;
}

void line_clear(deck_line *l)
{
    l->len = l->cur = 0;
    l->buf[0] = 0;
    l->hist_pos = -1;
}

static const char *hist_at(const deck_line *l, int back) /* 0 = newest */
{
    return l->hist[(l->hist_n - 1 - back) % LINE_HISTORY];
}

void line_commit(deck_line *l)
{
    if (l->len > 0 && !(l->hist_n > 0 && strcmp(hist_at(l, 0), l->buf) == 0)) {
        memcpy(l->hist[l->hist_n % LINE_HISTORY], l->buf, (size_t)l->len + 1);
        l->hist_n++;
    }
    line_clear(l);
}

static void load(deck_line *l, const char *s)
{
    size_t n = strlen(s);
    memcpy(l->buf, s, n + 1);
    l->len = l->cur = (int)n;
}

void line_history_prev(deck_line *l)
{
    int stored = l->hist_n < LINE_HISTORY ? l->hist_n : LINE_HISTORY;
    if (l->hist_pos + 1 >= stored) return;
    l->hist_pos++;
    load(l, hist_at(l, l->hist_pos));
}

void line_history_next(deck_line *l)
{
    if (l->hist_pos < 0) return;
    l->hist_pos--;
    if (l->hist_pos < 0) {
        l->len = l->cur = 0;
        l->buf[0] = 0;
    } else {
        load(l, hist_at(l, l->hist_pos));
    }
}
