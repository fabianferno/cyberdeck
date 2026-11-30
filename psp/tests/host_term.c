/* Host run of the PSP's TERM client (termclient.c, kbd.c, lineedit.c,
 * screen.c, ui.c, render.c, proto.c) against a real hub. It types through
 * the on-screen keyboard exactly as the d-pad would, uses raw mode, checks
 * what the shell printed, and saves a screenshot of the composed PSP screen.
 * Driven by hub/server/cclient_test.go.
 *
 *   host_term -k deck.key <ip> <port> <screenshot.ppm>
 */
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>

#include "net_tcp.h"
#include "render.h"
#include "rng.h"
#include "termclient.h"

uint64_t plat_now_us(void)
{
    struct timespec ts;
    clock_gettime(CLOCK_MONOTONIC, &ts);
    return (uint64_t)ts.tv_sec * 1000000u + (uint64_t)ts.tv_nsec / 1000u;
}

static deck_link link_;
static term_client tc;
static deck_frame frame;
static deck_renderer rend;
static uint32_t fb[FB_STRIDE * FB_HEIGHT];

static void die(const char *why)
{
    fprintf(stderr, "host_term: %s\n", why);
    exit(1);
}

/* Receives and handles frames for up to ms milliseconds. */
static void pump(int ms)
{
    uint64_t end = plat_now_us() + (uint64_t)ms * 1000u;
    while (plat_now_us() < end) {
        int rc = deck_poll(&link_, 10);
        if (rc < 0) die("link lost");
        if (rc > 0) {
            size_t n;
            if (deck_recv_frame(&link_, &n) != 0) die("receive failed");
            if (tc_on_frame(&tc, link_.rx, n, n + 18) != TC_OK) die("protocol error");
        }
        if (tc_tick(&tc) != TC_OK) die("send failed");
    }
}

static int screen_has(const char *want)
{
    char row[DECK_GRID_COLS + 1];
    for (int r = 0; r < tc.scr.rows; r++) {
        for (int c = 0; c < tc.scr.cols; c++) row[c] = (char)tc.scr.cells[r * DECK_GRID_COLS + c].ch;
        row[tc.scr.cols] = 0;
        if (strstr(row, want)) return 1;
    }
    return 0;
}

static void wait_for(const char *want)
{
    for (int i = 0; i < 100 && !screen_has(want); i++) pump(50);
    if (!screen_has(want)) {
        fprintf(stderr, "screen never showed \"%s\"\n", want);
        for (int r = 0; r < tc.scr.rows; r++) {
            for (int c = 0; c < tc.scr.cols; c++) fputc(tc.scr.cells[r * DECK_GRID_COLS + c].ch, stderr);
            fputc('\n', stderr);
        }
        exit(1);
    }
    printf("screen shows \"%s\"\n", want);
}

static void press(unsigned b)
{
    if (tc_on_buttons(&tc, b) == TC_ERROR) die("send failed");
}

/* Types one character with the d-pad and X, like a person would. */
static void type_with_dpad(char c)
{
    int layer, row, col;
    if (kbd_find(c, &layer, &row, &col) != 0) die("character not on the keyboard");
    while (layer >= 0 && tc.kbd.layer != layer) {
        while (tc.kbd.row != 3) press(BTN_DOWN);
        while (tc.kbd.col != 7) press(BTN_RIGHT);
        press(BTN_CROSS); /* layer key */
    }
    while (tc.kbd.row != row) press(row > tc.kbd.row ? BTN_DOWN : BTN_UP);
    while (tc.kbd.col != col) press(col > tc.kbd.col ? BTN_RIGHT : BTN_LEFT);
    press(BTN_CROSS);
}

static void write_ppm(const char *path)
{
    FILE *f = fopen(path, "wb");
    if (!f) die("cannot write screenshot");
    fprintf(f, "P6\n%d %d\n255\n", FB_WIDTH, FB_HEIGHT);
    for (int y = 0; y < FB_HEIGHT; y++)
        for (int x = 0; x < FB_WIDTH; x++) {
            uint32_t p = fb[y * FB_STRIDE + x];
            uint8_t rgb[3] = {(uint8_t)p, (uint8_t)(p >> 8), (uint8_t)(p >> 16)};
            fwrite(rgb, 1, 3, f);
        }
    fclose(f);
}

static int read_key(const char *path, uint8_t *out)
{
    FILE *f = fopen(path, "rb");
    if (!f) return -1;
    size_t n = fread(out, 1, DECK_PSK_SIZE, f);
    fclose(f);
    return n == DECK_PSK_SIZE ? 0 : -1;
}

int main(int argc, char **argv)
{
    uint8_t psk[DECK_PSK_SIZE], seed[DECK_SEED_SIZE], os_rand[32];
    if (argc != 6 || strcmp(argv[1], "-k") != 0) {
        fprintf(stderr, "usage: host_term -k deck.key <ip> <port> <screenshot.ppm>\n");
        return 2;
    }
    if (read_key(argv[2], psk) != 0) die("bad key file");
    FILE *ur = fopen("/dev/urandom", "rb");
    if (!ur || fread(os_rand, 1, sizeof os_rand, ur) != sizeof os_rand) die("no /dev/urandom");
    fclose(ur);
    rng_mix(os_rand, sizeof os_rand);
    rng_bytes(seed, sizeof seed);

    int fd = tcp_connect(argv[3], (uint16_t)atoi(argv[4]), TCP_CONNECT_TIMEOUT_MS);
    if (fd < 0) die("connect failed");
    if (deck_handshake(&link_, fd, psk, seed) != 0) die("handshake failed");

    tc_init(&tc, &link_, 1);
    if (tc_open(&tc) != TC_OK) die("open failed");
    for (int i = 0; i < 100 && tc.state == TC_OPENING; i++) pump(50);
    if (tc.state != TC_OPEN) die("TERM did not open");
    printf("term open: %dx%d\n", tc.scr.cols, tc.scr.rows);

    /* Line mode, typed on the on-screen keyboard. */
    const char *cmd = "echo PSP-$((6*7))";
    for (const char *p = cmd; *p; p++) type_with_dpad(*p);
    if (strcmp(tc.line.buf, cmd) != 0) die("line editor does not hold the typed command");
    press(BTN_START);
    wait_for("PSP-42");
    if (!tc.have_session) die("no SESSION from the hub");

    /* Wi-Fi drops: the socket dies under us. Reconnect, RESUME, same shell. */
    tc_type_text(&tc, "Y=kept$((3*3))");
    press(BTN_START);
    pump(200);
    tcp_close(fd);
    deck_link_wipe(&link_);
    rng_bytes(seed, sizeof seed);
    fd = tcp_connect(argv[3], (uint16_t)atoi(argv[4]), TCP_CONNECT_TIMEOUT_MS);
    if (fd < 0 || deck_handshake(&link_, fd, psk, seed) != 0) die("reconnect failed");
    if (tc_resume(&tc) != TC_OK) die("resume send failed");
    uint32_t before = tc.frames;
    for (int i = 0; i < 100 && (tc.resuming || tc.frames == before); i++) pump(50);
    if (tc.resumes != 1) die("hub did not resume the session");
    tc_type_text(&tc, "echo still-$Y");
    press(BTN_START);
    wait_for("still-kept9");
    printf("resumed the same shell after a reconnect\n");

    /* History: L recalls the last line. */
    press(BTN_L);
    if (strcmp(tc.line.buf, "echo still-$Y") != 0) die("L did not recall the last command");
    press(BTN_L);
    press(BTN_L);
    if (strcmp(tc.line.buf, cmd) != 0) die("L L L did not walk back through history");
    press(BTN_SELECT); /* raw mode; the recalled text stays local and unused */
    tc_type_text(&tc, "echo raw-$((2+3))");
    press(BTN_START);
    wait_for("raw-5");
    press(BTN_SELECT); /* back to line mode */
    line_clear(&tc.line);

    /* TAB completion in line mode: R sends the partial line and a TAB. */
    tc_type_text(&tc, "echo /usr/bi");
    press(BTN_R);
    pump(300);
    tc_type_text(&tc, "");
    press(BTN_START);
    wait_for("/usr/bin");

    /* Leave a realistic screen for the screenshot. */
    tc_type_text(&tc, "printf '\\342\\224\\214\\342\\224\\200 deck \\342\\224\\200\\342\\224\\220\\n'; ls /");
    press(BTN_START);
    wait_for("deck");
    pump(300);
    ui_status st = {TAB_TERM, LINK_UP, 0, 72, 63, 3, 4, "hub", 0, 0};
    tc_type_text(&tc, "git status");
    tc_compose(&tc, &frame, &st);
    render_init(&rend);
    render_frame(&rend, fb, FB_STRIDE, &frame);
    write_ppm(argv[5]);
    printf("frames %u, rtt %d ms\n", (unsigned)tc.frames, tc.rtt_ms);

    line_clear(&tc.line);
    tc_type_text(&tc, "exit");
    press(BTN_START);
    for (int i = 0; i < 100 && tc.state != TC_CLOSED; i++) pump(50);
    if (tc.state != TC_CLOSED) die("no 'shell exited' notice");
    printf("shell closed: %s\n", tc.notice);
    press(BTN_START); /* a new shell in the same session */
    for (int i = 0; i < 100 && tc.state != TC_OPEN; i++) pump(50);
    if (tc.state != TC_OPEN) die("START did not open a new shell");
    tc_type_text(&tc, "echo new-$((5*5))");
    press(BTN_START);
    wait_for("new-25");
    printf("new shell after exit\n");
    tcp_close(fd);
    deck_link_wipe(&link_);
    return 0;
}
