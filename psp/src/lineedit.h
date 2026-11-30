/* Line editor with local echo and history for TERM line mode. Fixed buffers;
 * portable C99. */
#ifndef DECK_LINEEDIT_H
#define DECK_LINEEDIT_H

#include "proto.h"

#define LINE_HISTORY 8

typedef struct {
    char buf[DECK_MAX_INPUT_LINE + 1];
    int len, cur;
    char hist[LINE_HISTORY][DECK_MAX_INPUT_LINE + 1];
    int hist_n;   /* entries stored */
    int hist_pos; /* -1 = editing a new line; else index back from newest */
} deck_line;

void line_init(deck_line *l);
int line_insert(deck_line *l, char c); /* 0, or -1 when full */
void line_backspace(deck_line *l);
void line_left(deck_line *l);
void line_right(deck_line *l);
void line_clear(deck_line *l);
/* Stores the line in history (if not empty or a repeat) and clears it. */
void line_commit(deck_line *l);
void line_history_prev(deck_line *l);
void line_history_next(deck_line *l);

#endif
