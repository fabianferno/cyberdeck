/* Host tests for the on-screen keyboard and the line editor (make test). */
#include <stdio.h>
#include <string.h>

#include "kbd.h"
#include "lineedit.h"

static int failures;

static void expect(const char *what, int cond)
{
    if (!cond) failures++;
    printf("%s  %s\n", cond ? "ok  " : "FAIL", what);
}

static void test_kbd(void)
{
    deck_kbd k;
    kbd_init(&k);
    expect("starts on q", kbd_selected(&k).kind == KB_CHAR && kbd_selected(&k).ch == 'q');
    kbd_move(&k, -1, 0);
    expect("left wraps to p", kbd_selected(&k).ch == 'p');
    kbd_move(&k, 0, -1);
    expect("up wraps to the bottom row (ENTER under p)", k.row == 3 && kbd_selected(&k).kind == KB_ENTER && k.col == 8);
    kbd_move(&k, 1, 0);
    expect("right from ENTER wraps to TAB", k.col == 0 && kbd_selected(&k).kind == KB_TAB);
    int kinds[5], cols[5];
    for (int i = 0; i < 5; i++) {
        kbd_move(&k, 1, 0);
        kinds[i] = kbd_selected(&k).kind;
        cols[i] = k.col;
    }
    expect("bottom row walks ESC ^C UP SPACE 123",
           kinds[0] == KB_ESC && kinds[1] == KB_CTRL_C && kinds[2] == KB_UP && kinds[3] == KB_CHAR && cols[3] == 4 &&
               kinds[4] == KB_LAYER && cols[4] == 7);
    kbd_move(&k, -1, 0);
    expect("left from 123 lands on SPACE's first column", k.col == 4 && kbd_selected(&k).ch == ' ');
    kbd_move(&k, 0, -1);
    kbd_move(&k, 1, 0);
    kbd_move(&k, 1, 0);
    kbd_move(&k, 0, 1);
    expect("down from 'm' (col 6) lands on SPACE", k.row == 3 && k.col == 4);

    int all = 1;
    for (int c = 0x20; c < 0x7F; c++) {
        int layer, row, col;
        if (kbd_find((char)c, &layer, &row, &col) != 0) {
            printf("      missing %c\n", c);
            all = 0;
        }
    }
    expect("every printable ASCII character is on some layer", all);
    for (int i = 0; i < KB_LAYERS; i++) kbd_next_layer(&k);
    expect("layer key cycles back to abc", k.layer == KB_ABC);
}

static void test_line(void)
{
    deck_line l;
    line_init(&l);
    for (const char *p = "ls -a"; *p; p++) line_insert(&l, *p);
    line_left(&l);
    line_left(&l);
    line_insert(&l, 'X');
    expect("insert at the cursor", strcmp(l.buf, "ls X-a") == 0 && l.cur == 4);
    line_backspace(&l);
    line_backspace(&l);
    expect("backspace before the cursor", strcmp(l.buf, "ls-a") == 0 && l.cur == 2);
    line_commit(&l);
    expect("commit clears", l.len == 0 && l.buf[0] == 0);

    for (int i = 0; i < 10; i++) {
        char cmd[8];
        snprintf(cmd, sizeof cmd, "cmd%d", i);
        for (char *p = cmd; *p; p++) line_insert(&l, *p);
        line_commit(&l);
    }
    line_history_prev(&l);
    expect("history: newest first", strcmp(l.buf, "cmd9") == 0);
    for (int i = 0; i < 20; i++) line_history_prev(&l);
    expect("history keeps the last 8", strcmp(l.buf, "cmd2") == 0);
    line_history_next(&l);
    expect("history next", strcmp(l.buf, "cmd3") == 0);
    for (int i = 0; i < 20; i++) line_history_next(&l);
    expect("past the newest: empty line", l.len == 0);

    line_insert(&l, 'a');
    line_commit(&l);
    line_insert(&l, 'a');
    line_commit(&l);
    line_history_prev(&l);
    line_history_prev(&l);
    expect("repeats stored once", strcmp(l.buf, "cmd9") == 0);

    line_clear(&l);
    int ok = 1;
    for (int i = 0; i < DECK_MAX_INPUT_LINE; i++) ok &= line_insert(&l, 'x') == 0;
    expect("240 characters fit", ok && l.len == DECK_MAX_INPUT_LINE);
    expect("the 241st is refused", line_insert(&l, 'x') != 0 && l.len == DECK_MAX_INPUT_LINE);
}

int main(void)
{
    test_kbd();
    test_line();
    if (failures) {
        printf("\n%d input check(s) FAILED\n", failures);
        return 1;
    }
    printf("\nall input checks passed\n");
    return 0;
}
