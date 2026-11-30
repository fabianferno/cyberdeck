/* Host test for the renderer and UI bars (M5). Checks that only changed cells
 * are redrawn and that cells land where expected, and writes a preview image
 * of a sample screen (build/preview.ppm) for eyeballing the font and palette:
 *
 *   build/host_render && python3 -c "from PIL import Image; Image.open('build/preview.ppm').save('preview.png')"
 */
#include <stdio.h>
#include <string.h>

#include "font.h"
#include "render.h"
#include "ui.h"

static int failures;

static void expect(const char *what, int cond)
{
    if (!cond) failures++;
    printf("%s  %s\n", cond ? "ok  " : "FAIL", what);
}

static uint32_t fb[FB_STRIDE * FB_HEIGHT];
static deck_frame frame;
static deck_renderer rend;
static deck_screen scr;

static void put_line(deck_screen *s, int row, const char *text, uint8_t attr)
{
    for (int c = 0; text[c] && c < s->cols; c++) {
        s->cells[row * DECK_GRID_COLS + c].ch = (uint8_t)text[c];
        s->cells[row * DECK_GRID_COLS + c].attr = attr;
    }
}

static void write_ppm(const char *path)
{
    FILE *f = fopen(path, "wb");
    if (!f) return;
    fprintf(f, "P6\n%d %d\n255\n", FB_WIDTH, FB_HEIGHT);
    for (int y = 0; y < FB_HEIGHT; y++)
        for (int x = 0; x < FB_WIDTH; x++) {
            uint32_t p = fb[y * FB_STRIDE + x];
            uint8_t rgb[3] = {(uint8_t)p, (uint8_t)(p >> 8), (uint8_t)(p >> 16)};
            fwrite(rgb, 1, 3, f);
        }
    fclose(f);
}

int main(void)
{
    /* A hub TERM view of 60x32. */
    screen_init(&scr, 60, 32, DECK_ATTR(PAL_FG, PAL_BG, 0));
    put_line(&scr, 0, "deck@hub:~$ ls -la", DECK_ATTR(PAL_FG, PAL_BG, 0));
    put_line(&scr, 1, "drwxr-xr-x  5 deck deck 4096 Nov 30 10:12 .", DECK_ATTR(PAL_DIM, PAL_BG, 0));
    put_line(&scr, 2, "-rw-r--r--  1 deck deck  220 Nov 30 10:12 hub.toml", DECK_ATTR(PAL_DIM, PAL_BG, 0));
    put_line(&scr, 3, "deck@hub:~$ git status", DECK_ATTR(PAL_FG, PAL_BG, 0));
    put_line(&scr, 4, "On branch main", DECK_ATTR(PAL_FG, PAL_BG, 0));
    put_line(&scr, 5, " modified:   psp/src/ui.c", DECK_ATTR(PAL_ERR, PAL_BG, 0));
    put_line(&scr, 6, "Bold text  Plain text", DECK_ATTR(PAL_ACCENT, PAL_BG, 0));
    put_line(&scr, 6, "Bold text", DECK_ATTR(PAL_ACCENT, PAL_BG, 1));
    put_line(&scr, 8, "\x94\x92\x92\x92\x92\x92\x92\x92\x92\x92\x92\x92\x95", DECK_ATTR(PAL_BORDER, PAL_BG, 0));
    put_line(&scr, 9, "\x93 \x82 RUN qm \x93", DECK_ATTR(PAL_ACCENT, PAL_BG, 0));
    put_line(&scr, 10, "\x93 \x84 WAIT ci \x93", DECK_ATTR(PAL_WARN, PAL_BG, 0));
    put_line(&scr, 11, "\x96\x92\x92\x92\x92\x92\x92\x92\x92\x92\x92\x92\x97", DECK_ATTR(PAL_BORDER, PAL_BG, 0));
    char glyphs[80];
    int n = 0;
    for (int g = 0x80; g <= 0xA3; g++) glyphs[n++] = (char)g, glyphs[n++] = ' ';
    glyphs[n] = 0;
    put_line(&scr, 13, glyphs, DECK_ATTR(PAL_FG, PAL_BG, 0));
    put_line(&scr, 14, " !\"#$%&'()*+,-./0123456789:;<=>?@ABCDEFGHIJKLMNOPQRSTUVWXYZ[", DECK_ATTR(PAL_FG, PAL_BG, 0));
    put_line(&scr, 15, "\\]^_`abcdefghijklmnopqrstuvwxyz{|}~", DECK_ATTR(PAL_FG, PAL_BG, 0));
    for (int i = 0; i < 8; i++) {
        scr.cells[17 * DECK_GRID_COLS + i * 2].ch = '#';
        scr.cells[17 * DECK_GRID_COLS + i * 2].attr = DECK_ATTR(PAL_INK, i, 0);
        scr.cells[17 * DECK_GRID_COLS + 20 + i].ch = 0x99;
        scr.cells[17 * DECK_GRID_COLS + 20 + i].attr = DECK_ATTR(i + 8, 0, 0);
    }
    put_line(&scr, 19, "deck@hub:~$ ", DECK_ATTR(PAL_FG, PAL_BG, 0));
    scr.cur_col = 12, scr.cur_row = 19, scr.cur_visible = 1;

    ui_status st = {TAB_TERM, LINK_UP, 84, 72, 63, 3, 4, "~/cyberdeck", 37, 41};
    ui_clear(&frame);
    ui_status_bar(&frame, &st);
    ui_blit_screen(&frame, &scr, UI_CONTENT_ROW, UI_CONTENT_ROWS);
    ui_hint_bar(&frame, "\x87 KEY \x89 BKSP \x83 HIDE START ENTER SELECT RAW", "1 NEEDS YOU \xa2 SELECT");

    render_init(&rend);
    int drawn = render_frame(&rend, fb, FB_STRIDE, &frame);
    expect("first frame draws every cell", drawn == DECK_GRID_COLS * DECK_GRID_ROWS);
    expect("unchanged frame draws nothing", render_frame(&rend, fb, FB_STRIDE, &frame) == 0);

    expect("status bar starts with the diamond", frame.cells[0][0].ch == G_DIAMOND);
    expect("busy TERM bar keeps link, delta and KB/s", frame.cells[0][59].ch == '3' /* ...B63: clock dropped */);
    ui_status agents = st;
    agents.tab = TAB_AGENTS;
    deck_frame tmp;
    ui_clear(&tmp);
    ui_status_bar(&tmp, &agents);
    expect("AGENTS bar has room for the clock", tmp.cells[0][59].ch == '4' && tmp.cells[0][56].ch == '3');
    expect("cursor drawn inverted", DECK_ATTR_BG(frame.cells[1 + 19][12].attr) == PAL_ACCENT);
    write_ppm("build/preview.ppm");

    /* top-left pixel of the 'd' at content row 1, col 0 */
    frame.cells[1][0].ch = 'X';
    expect("one changed cell draws one cell", render_frame(&rend, fb, FB_STRIDE, &frame) == 1);
    uint32_t px = fb[8 * FB_STRIDE + 0]; /* row 1, col 0, pixel (0,0): 'X' row 0 bits 0x33 -> lit */
    expect("glyph pixel lit in fg colour", px == deck_palette[PAL_FG]);
    expect("background pixel in bg colour", fb[8 * FB_STRIDE + 2] == deck_palette[PAL_BG]);

    ui_status lost = st;
    lost.link = LINK_LOST;
    ui_status_bar(&frame, &lost);
    int found = 0;
    for (int c = 0; c < DECK_GRID_COLS - 4; c++)
        if (memcmp(&frame.cells[0][c].ch, "L", 1) == 0 && frame.cells[0][c + 1].ch == 'I' && frame.cells[0][c + 5].ch == 'L')
            found = 1;
    expect("LINK LOST shown in the status bar", found);

    if (failures) {
        printf("\n%d render check(s) FAILED\n", failures);
        return 1;
    }
    printf("\nall render checks passed (preview: build/preview.ppm)\n");
    return 0;
}
