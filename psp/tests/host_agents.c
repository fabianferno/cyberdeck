/* Host run of the PSP's AGENTS tab (agentsclient.c and friends) against a
 * real hub with the demo adapter. Uses the buttons a person would: SELECT to
 * jump to the oldest approval, a hold of X for the prod one (and a release
 * that is too early), a note typed on the keyboard, deny, detail, a command,
 * snooze. Saves screenshots of the list and the dialog. Driven by
 * hub/server/cclient_test.go.
 *
 *   host_agents -k deck.key <ip> <port> <list.ppm> <dialog.ppm>
 */
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>

#include "agentsclient.h"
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
static agents_client ac;
static deck_frame frame;
static deck_renderer rend;
static uint32_t fb[FB_STRIDE * FB_HEIGHT];

static void die(const char *why)
{
    fprintf(stderr, "host_agents: %s (view %d, %d agents, %d approvals, notice \"%s\")\n", why, ac.view,
            ac.n_agents, ac.n_queue, ac.notice);
    exit(1);
}

/* Receives frames for up to ms milliseconds; `held` buttons stay down. */
static void pump_held(int ms, unsigned held)
{
    uint64_t end = plat_now_us() + (uint64_t)ms * 1000u;
    while (plat_now_us() < end) {
        int rc = deck_poll(&link_, 10);
        if (rc < 0) die("link lost");
        if (rc > 0) {
            size_t n;
            if (deck_recv_frame(&link_, &n) != 0) die("receive failed");
            if (ac_on_frame(&ac, link_.rx, n) != AC_OK) die("protocol error");
        }
        if (ac_on_buttons(&ac, 0, held) == AC_ERROR) die("send failed");
    }
}

static void pump(int ms) { pump_held(ms, 0); }

static void press(unsigned b)
{
    if (ac_on_buttons(&ac, b, b) == AC_ERROR) die("send failed");
}

static void wait_until(int (*cond)(void), const char *what)
{
    for (int i = 0; i < 100 && !cond(); i++) pump(50);
    if (!cond()) die(what);
}

static int ready(void) { return ac.open && ac.n_agents == 5 && ac.n_queue == 2; }
static int detail_ready(void) { return ac.detail_ready; }
static int no_queue(void) { return ac.n_queue == 0; }
static int two_queued(void) { return ac.n_queue == 2; }

static const deck_agent *agent(const char *name)
{
    for (int i = 0; i < ac.n_agents; i++)
        if (strcmp(ac.agents[i].name, name) == 0) return &ac.agents[i];
    die("agent missing");
    return NULL;
}

static int deploy_done(void) { return agent("deploy")->state == 4; }
static int ci_skipped(void) { return strstr(agent("ci")->sum, "(later)") != NULL; }
static int scraper_running(void) { return strstr(agent("scraper")->sum, "back up") != NULL; }

static void type_text(const char *s)
{
    for (; *s; s++) {
        int layer, row, col;
        if (kbd_find(*s, &layer, &row, &col) != 0) die("character not on the keyboard");
        while (layer >= 0 && ac.kbd.layer != layer) {
            while (ac.kbd.row != 3) press(BTN_DOWN);
            while (ac.kbd.col != 7) press(BTN_RIGHT);
            press(BTN_CROSS);
        }
        while (ac.kbd.row != row) press(row > ac.kbd.row ? BTN_DOWN : BTN_UP);
        while (ac.kbd.col != col) press(col > ac.kbd.col ? BTN_RIGHT : BTN_LEFT);
        press(BTN_CROSS);
    }
}

static void screenshot(const char *path)
{
    ui_status st = {TAB_AGENTS, LINK_UP, 84, 72, 63, 3, 4, NULL, 0, 0};
    ac_compose(&ac, &frame, &st);
    render_init(&rend);
    render_frame(&rend, fb, FB_STRIDE, &frame);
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

int main(int argc, char **argv)
{
    uint8_t psk[DECK_PSK_SIZE], seed[DECK_SEED_SIZE], os_rand[32];
    if (argc != 7 || strcmp(argv[1], "-k") != 0) {
        fprintf(stderr, "usage: host_agents -k deck.key <ip> <port> <list.ppm> <dialog.ppm>\n");
        return 2;
    }
    FILE *kf = fopen(argv[2], "rb");
    if (!kf || fread(psk, 1, sizeof psk, kf) != sizeof psk) die("bad key file");
    fclose(kf);
    FILE *ur = fopen("/dev/urandom", "rb");
    if (!ur || fread(os_rand, 1, sizeof os_rand, ur) != sizeof os_rand) die("no /dev/urandom");
    fclose(ur);
    rng_mix(os_rand, sizeof os_rand);
    rng_bytes(seed, sizeof seed);
    int fd = tcp_connect(argv[3], (uint16_t)atoi(argv[4]), TCP_CONNECT_TIMEOUT_MS);
    if (fd < 0 || deck_handshake(&link_, fd, psk, seed) != 0) die("connect/handshake failed");

    ac_init(&ac, &link_, 2);
    if (ac_open(&ac) != AC_OK) die("open failed");
    wait_until(ready, "agent list and two approvals");
    printf("agents: %d, approvals waiting: %d, badge \"%s\"\n", ac.n_agents, ac.n_queue, ac_badge(&ac));
    screenshot(argv[5]);

    /* SELECT: the oldest approval, the prod migration. */
    press(BTN_SELECT);
    if (ac.view != AC_APPROVAL || !ac.queue[0].a.prod) die("SELECT did not open the prod approval");
    press(BTN_CROSS);
    pump_held(300, BTN_CROSS);
    pump(100); /* released after 0.3 s */
    if (ac.n_queue != 2 || ac.view != AC_APPROVAL) die("an early release approved anyway");
    printf("early release: nothing sent\n");
    press(BTN_CROSS);
    pump_held(500, BTN_CROSS);
    screenshot(argv[6]); /* mid-hold: half the bar */
    pump_held(700, BTN_CROSS);
    if (ac.n_queue != 1) die("1 s hold did not approve");
    wait_until(deploy_done, "deploy DONE after approval");
    printf("prod approval: approved after a 1 s hold, deploy %s\n", agent("deploy")->sum);

    /* The branch cleanup: note "later", then deny. */
    press(BTN_SELECT);
    if (ac.view != AC_APPROVAL) die("no dialog");
    press(BTN_SQUARE);
    type_text("later");
    press(BTN_START);
    if (ac.view != AC_APPROVAL || strcmp(ac.note, "later") != 0) die("note not attached");
    press(BTN_CIRCLE);
    wait_until(no_queue, "queue empty");
    wait_until(ci_skipped, "ci shows the note");
    printf("denied with note: ci %s\n", agent("ci")->sum);

    /* Detail of an agent. */
    while (ac.sel != 0) press(BTN_UP);
    press(BTN_TRIANGLE);
    wait_until(detail_ready, "detail");
    if (ac.detail.cells[0].ch != 'q' || ac.detail.cells[1].ch != 'm') die("detail is not about qm");
    press(BTN_CIRCLE);
    if (ac.view != AC_LIST) die("O did not leave the detail");
    printf("detail: %d rows\n", ac.detail.rows);

    /* Command to the failed scraper. */
    while (strcmp(ac.agents[ac.sel].name, "scraper") != 0) press(BTN_DOWN);
    press(BTN_SQUARE);
    type_text("restart");
    press(BTN_START);
    wait_until(scraper_running, "scraper restarted");
    printf("command: scraper %s\n", agent("scraper")->sum);

    /* The next round arrives; snooze one. */
    wait_until(two_queued, "next round of approvals");
    press(BTN_SELECT);
    press(BTN_START);
    pump(400);
    if (ac.n_queue != 1) die("snooze did not remove the approval");
    printf("snoozed: %d left\n", ac.n_queue);

    tcp_close(fd);
    deck_link_wipe(&link_);
    return 0;
}
