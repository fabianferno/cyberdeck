/* psp-deck: TERM shell over the encrypted link, plus the M3/M4 bench.
 *
 * On start: runs the crypto/protocol self-test (the Go-generated vectors, on
 * device), times the crypto, loads deck.cfg and deck.key. Menu:
 *
 *   X         the deck: AGENTS (home) and TERM on the hub (encrypted; needs deck.key)
 *   TRIANGLE  encrypted bench against the hub (host:port)
 *   SQUARE    plaintext bench against tools/benchhub (host:bench_port, LAN only)
 *   SELECT    run the self-test again
 *   O         exit
 *
 * Bench results are shown and appended to bench.txt next to EBOOT.PBP.
 */
#include <pspctrl.h>
#include <pspdebug.h>
#include <pspdisplay.h>
#include <pspge.h>
#include <pspkernel.h>
#include <pspnet.h>
#include <pspnet_apctl.h>
#include <pspnet_inet.h>
#include <psppower.h>
#include <psprtc.h>
#include <psputility.h>
#include <pspwlan.h>
#include <stdio.h>
#include <string.h>
#include <time.h>

#include "bench.h"
#include "config.h"
#include "monocypher.h"
#include "net_tcp.h"
#include "render.h"
#include "rng.h"
#include "selftest.h"
#include "agentsclient.h"
#include "termclient.h"

PSP_MODULE_INFO("DECK", 0, 0, 9);
PSP_MAIN_THREAD_ATTR(THREAD_ATTR_USER);
PSP_HEAP_SIZE_KB(4096); /* leave the rest of user memory for the net modules */

#define BENCH_BYTES (128u * 1024u)
#define WIFI_TIMEOUT_US (30u * 1000u * 1000u)

#define COL_TEXT 0xFFDFEFCF /* ABGR: fg #CFEFDF */
#define COL_DIM 0xFF9BA88F
#define COL_ACCENT 0xFFB2FF7C
#define COL_WARN 0xFF47B5FF
#define COL_ERR 0xFF7A7AFF

#define say pspDebugScreenPrintf

/* Large state lives in static storage: the main thread stack is small, and
 * nothing in the render/net loop allocates. */
static deck_link link_;
static term_client term_;
static deck_frame frame_;
static deck_renderer rend_;
static char report[1024];
static char base_dir[128]; /* directory of EBOOT.PBP, with trailing slash */
static uint8_t psk[DECK_PSK_SIZE];
static int have_key;
static int selftest_failures = -1;
static int selftest_checks;
static char speed[256];

uint64_t plat_now_us(void) { return (uint64_t)sceKernelGetSystemTimeWide(); }

static int exit_callback(int arg1, int arg2, void *common)
{
    (void)arg1, (void)arg2, (void)common;
    sceKernelExitGame();
    return 0;
}

static int callback_thread(SceSize args, void *argp)
{
    (void)args, (void)argp;
    sceKernelRegisterExitCallback(sceKernelCreateCallback("exit", exit_callback, NULL));
    sceKernelSleepThreadCB();
    return 0;
}

static void color(u32 c) { pspDebugScreenSetTextColor(c); }

static void status(u32 c, const char *label, const char *text)
{
    color(c);
    say("%-6s", label);
    color(COL_TEXT);
    say(" %s\n", text);
}

static void set_base_dir(const char *argv0)
{
    const char *slash = argv0 ? strrchr(argv0, '/') : NULL;
    size_t n = slash ? (size_t)(slash - argv0) + 1 : 0;
    if (n == 0 || n >= sizeof base_dir) {
        strcpy(base_dir, "ms0:/PSP/GAME/DECK/");
        return;
    }
    memcpy(base_dir, argv0, n);
    base_dir[n] = 0;
}

static FILE *open_in_base(const char *name, const char *mode)
{
    char path[192];
    snprintf(path, sizeof path, "%s%s", base_dir, name);
    return fopen(path, mode);
}

static int load_config(deck_config *cfg, char *err, size_t err_cap)
{
    static char text[512];
    FILE *f = open_in_base("deck.cfg", "r");
    if (!f) {
        snprintf(err, err_cap, "deck.cfg not found in %s", base_dir);
        return -1;
    }
    size_t n = fread(text, 1, sizeof text, f);
    fclose(f);
    return config_parse(text, n, cfg, err, err_cap);
}

/* deck.key: exactly 32 raw bytes, the same file as the hub's psk_file. */
static void load_key(void)
{
    uint8_t extra;
    FILE *f = open_in_base("deck.key", "rb");
    have_key = 0;
    if (!f) {
        status(COL_WARN, "key", "deck.key not found: TERM and encrypted bench disabled");
        return;
    }
    size_t n = fread(psk, 1, sizeof psk, f);
    int more = fread(&extra, 1, 1, f) == 1;
    fclose(f);
    if (n != sizeof psk || more) {
        crypto_wipe(psk, sizeof psk);
        status(COL_ERR, "key", "deck.key must be exactly 32 bytes (copy the hub's file)");
        return;
    }
    have_key = 1;
    status(COL_DIM, "key", "deck.key loaded");
}

/* ---- entropy ----
 * No CSPRNG is reachable from user mode, so mix what we have: scheduler and
 * timer jitter, wall clock, MAC address, a seed file carried across runs,
 * Wi-Fi join timing, button-press timing and network arrival times. See
 * rng.h for why this is acceptable. */

static void entropy_jitter(int samples)
{
    static uint32_t t[256];
    if (samples > 256) samples = 256;
    for (int i = 0; i < samples; i++) {
        uint32_t a = sceKernelGetSystemTimeLow();
        sceKernelDelayThread(i & 1); /* yield: wake-up latency varies */
        t[i] = sceKernelGetSystemTimeLow() - a;
    }
    rng_mix(t, (size_t)samples * sizeof t[0]);
}

static void entropy_boot(void)
{
    uint8_t mac[8] = {0}, seed[64];
    time_t now = time(NULL);
    rng_mix_u64(plat_now_us());
    rng_mix(&now, sizeof now);
    sceWlanGetEtherAddr(mac);
    rng_mix(mac, sizeof mac);
    entropy_jitter(256);

    /* deck.seed: mix the previous run's seed in, write a fresh one at once. */
    FILE *f = open_in_base("deck.seed", "rb");
    if (f) {
        size_t n = fread(seed, 1, sizeof seed, f);
        fclose(f);
        rng_mix(seed, n);
    }
    rng_bytes(seed, sizeof seed);
    f = open_in_base("deck.seed", "wb");
    if (f) {
        fwrite(seed, 1, sizeof seed, f);
        fclose(f);
    }
    crypto_wipe(seed, sizeof seed);
}

/* ---- self-test ---- */

/* Only failures are listed: the full list (~130 lines) does not fit. */
static void selftest_log(int ok, const char *what)
{
    selftest_checks++;
    if (!ok) status(COL_ERR, "FAIL", what);
}

static void run_selftest(void)
{
    char line[96];
    selftest_checks = 0;
    selftest_failures = selftest_run(selftest_log);
    selftest_speed(speed, sizeof speed);
    snprintf(line, sizeof line, "%d/%d vector checks passed", selftest_checks - selftest_failures, selftest_checks);
    status(selftest_failures ? COL_ERR : COL_ACCENT, "self", line);
    color(COL_DIM);
    say("%s", speed);
}

/* ---- network ---- */

static const char *apctl_state_name(int s)
{
    switch (s) {
    case PSP_NET_APCTL_STATE_DISCONNECTED: return "disconnected";
    case PSP_NET_APCTL_STATE_SCANNING: return "scanning";
    case PSP_NET_APCTL_STATE_JOINING: return "joining";
    case PSP_NET_APCTL_STATE_GETTING_IP: return "getting IP";
    case PSP_NET_APCTL_STATE_GOT_IP: return "got IP";
    case PSP_NET_APCTL_STATE_EAP_AUTH: return "authenticating";
    case PSP_NET_APCTL_STATE_KEY_EXCHANGE: return "key exchange";
    default: return "?";
    }
}

/* Loads the network modules and starts the stack. */
static int net_init(char *err, size_t err_cap)
{
    int rc;
    if ((rc = sceUtilityLoadNetModule(PSP_NET_MODULE_COMMON)) < 0 ||
        (rc = sceUtilityLoadNetModule(PSP_NET_MODULE_INET)) < 0) {
        snprintf(err, err_cap, "loading net modules failed (%08X)", (unsigned)rc);
        return -1;
    }
    if ((rc = sceNetInit(128 * 1024, 42, 4 * 1024, 42, 4 * 1024)) < 0 ||
        (rc = sceNetInetInit()) < 0 || (rc = sceNetApctlInit(0x8000, 48)) < 0) {
        snprintf(err, err_cap, "network init failed (%08X)", (unsigned)rc);
        return -1;
    }
    return 0;
}

/* The connection slot actually joined; wifi_poll rejoins the same one. */
static int wifi_profile;

#define PROFILE_SCAN_MAX 24 /* slots are not renumbered when connections are deleted */

/* Picks the saved connection to join: `want` if that slot holds one, else
 * the first slot that does (deleting and re-adding a connection moves it to
 * another slot, while the XMB still lists it first). Returns the slot, or
 * -1 if there are no saved connections. */
static int pick_profile(int want)
{
    char line[96], name[40];
    int id = -1;
    if (sceUtilityCheckNetParam(want) == 0) {
        id = want;
    } else {
        for (int i = 1; i <= PROFILE_SCAN_MAX && id < 0; i++)
            if (sceUtilityCheckNetParam(i) == 0) id = i;
        if (id < 0) return -1;
    }
    netData d;
    memset(&d, 0, sizeof d);
    name[0] = 0;
    if (sceUtilityGetNetParam(id, PSP_NETPARAM_NAME, &d) == 0) {
        size_t n = 0;
        for (const char *p = d.asString; *p && n < sizeof name - 1; p++)
            name[n++] = (*p >= 0x20 && *p <= 0x7E) ? *p : '?';
        name[n] = 0;
    }
    if (id == want) snprintf(line, sizeof line, "connection %d \"%s\"", id, name);
    else snprintf(line, sizeof line, "connection %d is empty: using %d \"%s\"", want, id, name);
    status(COL_DIM, "wifi", line);
    return id;
}

/* Joins the saved network connection `profile` and waits for an IP address. */
static int wifi_connect(int want, char *err, size_t err_cap)
{
    if (!sceWlanGetSwitchState()) {
        snprintf(err, err_cap, "WLAN switch is off");
        return -1;
    }
    int profile = pick_profile(want);
    if (profile < 0) {
        snprintf(err, err_cap, "no saved network connections (Settings > Network Settings)");
        return -1;
    }
    wifi_profile = profile;
    int rc = sceNetApctlConnect(profile);
    if (rc < 0) {
        snprintf(err, err_cap, "connection %d: connect failed (%08X)", profile, (unsigned)rc);
        return -1;
    }
    int last = -1, advanced = 0;
    uint64_t start = plat_now_us();
    for (;;) {
        int state = 0;
        if ((rc = sceNetApctlGetState(&state)) < 0) {
            snprintf(err, err_cap, "apctl state failed (%08X)", (unsigned)rc);
            return -1;
        }
        if (state != last) {
            rng_mix_u64(plat_now_us()); /* radio timing */
            status(COL_DIM, "wifi", apctl_state_name(state));
            last = state;
        }
        if (state == PSP_NET_APCTL_STATE_GOT_IP) return 0;
        if (state > PSP_NET_APCTL_STATE_DISCONNECTED) advanced = 1;
        if (advanced && state == PSP_NET_APCTL_STATE_DISCONNECTED) {
            snprintf(err, err_cap, "could not join connection %d (wrong password or out of range?)", profile);
            return -1;
        }
        if (plat_now_us() - start > WIFI_TIMEOUT_US) {
            snprintf(err, err_cap, "timed out joining connection %d", profile);
            return -1;
        }
        scePowerTick(PSP_POWER_TICK_ALL);
        sceKernelDelayThread(50 * 1000);
    }
}

static int ensure_wifi(const deck_config *cfg)
{
    char err[96];
    int state = 0;
    sceNetApctlGetState(&state);
    if (state == PSP_NET_APCTL_STATE_GOT_IP) return 0;
    if (wifi_connect(cfg->profile, err, sizeof err) != 0) {
        status(COL_ERR, "error", err);
        sceNetApctlDisconnect();
        return -1;
    }
    return 0;
}

/* Connects and runs the handshake. 0 with link_ encrypted, or -1 (shown
 * unless quiet: TERM's reconnects must not print over the grid). */
static int connect_secure(const deck_config *cfg, int *fd_out, int quiet)
{
    char line[96];
    int fd = tcp_connect(cfg->host, cfg->port, TCP_CONNECT_TIMEOUT_MS);
    rng_mix_u64(plat_now_us());
    if (fd < 0) {
        if (!quiet) status(COL_ERR, "error", "TCP connect failed: is the hub running and reachable?");
        return -1;
    }
    uint8_t seed[DECK_SEED_SIZE];
    entropy_jitter(32);
    rng_bytes(seed, sizeof seed);
    uint64_t t0 = plat_now_us();
    int rc = deck_handshake(&link_, fd, psk, seed);
    crypto_wipe(seed, sizeof seed);
    rng_mix_u64(plat_now_us()); /* network arrival time */
    if (rc != 0) {
        tcp_close(fd);
        deck_link_wipe(&link_);
        if (!quiet) status(COL_ERR, "error", "handshake failed: wrong deck.key, or port is not the hub");
        return -1;
    }
    *fd_out = fd;
    if (quiet) return 0;
    uint32_t us = (uint32_t)(plat_now_us() - t0);
    snprintf(line, sizeof line, "encrypted, handshake %u.%u ms (incl. 1 RTT)", (unsigned)(us / 1000),
             (unsigned)(us % 1000 / 100));
    status(COL_ACCENT, "link", line);
    return 0;
}

/* ---- bench (M3/M4) ---- */

static void progress(const char *step)
{
    scePowerTick(PSP_POWER_TICK_ALL);
    status(COL_DIM, "run", step);
}

static void save_report(const deck_config *cfg, uint16_t port, const char *mode, const char *ip, int strength)
{
    FILE *f = open_in_base("bench.txt", "a");
    if (!f) {
        status(COL_WARN, "warn", "could not write bench.txt");
        return;
    }
    fprintf(f, "--- psp %s -> %s:%u  signal %d%%  %u bytes/run  %s\n%s%s\n", ip, cfg->host, (unsigned)port, strength,
            (unsigned)BENCH_BYTES, mode, mode[0] == 'e' ? speed : "", report);
    fclose(f);
    status(COL_DIM, "saved", "bench.txt");
}

static void run_bench(const deck_config *cfg, int secure)
{
    char line[96];
    SceNetApctlInfo info;
    char ip[16] = "?";
    int strength = -1, fd = -1;
    uint16_t port = secure ? cfg->port : cfg->bench_port;
    if (sceNetApctlGetInfo(PSP_NET_APCTL_INFO_IP, &info) == 0) snprintf(ip, sizeof ip, "%s", info.ip);
    if (sceNetApctlGetInfo(PSP_NET_APCTL_INFO_STRENGTH, &info) == 0) strength = info.strength;

    snprintf(line, sizeof line, "%s:%u %s (psp %s, signal %d%%)", cfg->host, (unsigned)port,
             secure ? "encrypted" : "PLAINTEXT", ip, strength);
    status(COL_DIM, "hub", line);

    if (secure) {
        if (connect_secure(cfg, &fd, 0) != 0) return;
    } else {
        fd = tcp_connect(cfg->host, port, TCP_CONNECT_TIMEOUT_MS);
        if (fd < 0) {
            status(COL_ERR, "error", "TCP connect failed: is benchhub running and reachable?");
            return;
        }
        deck_link_init_plain(&link_, fd);
    }

    bench_result r;
    int rc = bench_run(&link_, BENCH_BYTES, &r, progress);
    tcp_close(fd);
    deck_link_wipe(&link_);
    if (rc != 0) {
        status(COL_ERR, "error", r.error);
        return;
    }
    bench_format(&r, report, sizeof report);
    color(COL_ACCENT);
    say("\n%s\n", report);
    save_report(cfg, port, secure ? "encrypted" : "plaintext", ip, strength);
}

/* ---- TERM ---- */

#define STICK_DEAD_ZONE 80 /* of 127 */

static unsigned read_buttons(void)
{
    SceCtrlData pad;
    sceCtrlPeekBufferPositive(&pad, 1);
    unsigned b = 0, p = pad.Buttons;
    if (p & PSP_CTRL_UP) b |= BTN_UP;
    if (p & PSP_CTRL_DOWN) b |= BTN_DOWN;
    if (p & PSP_CTRL_LEFT) b |= BTN_LEFT;
    if (p & PSP_CTRL_RIGHT) b |= BTN_RIGHT;
    if (p & PSP_CTRL_CROSS) b |= BTN_CROSS;
    if (p & PSP_CTRL_CIRCLE) b |= BTN_CIRCLE;
    if (p & PSP_CTRL_TRIANGLE) b |= BTN_TRIANGLE;
    if (p & PSP_CTRL_SQUARE) b |= BTN_SQUARE;
    if (p & PSP_CTRL_LTRIGGER) b |= BTN_L;
    if (p & PSP_CTRL_RTRIGGER) b |= BTN_R;
    if (p & PSP_CTRL_START) b |= BTN_START;
    if (p & PSP_CTRL_SELECT) b |= BTN_SELECT;
    /* The analog stick acts as the d-pad (same auto-repeat when held). Only
     * the dominant axis counts, so a diagonal push does not move twice; the
     * dead zone is wide because worn PSP sticks drift. */
    int dx = (int)pad.Lx - 128, dy = (int)pad.Ly - 128;
    int ax = dx < 0 ? -dx : dx, ay = dy < 0 ? -dy : dy;
    if (ax > STICK_DEAD_ZONE || ay > STICK_DEAD_ZONE) {
        if (ax >= ay) b |= dx < 0 ? BTN_LEFT : BTN_RIGHT;
        else b |= dy < 0 ? BTN_UP : BTN_DOWN;
    }
    return b;
}

/* Fills the platform parts of the status bar (refreshed every 2 s: the
 * calls are cheap but not free). */
static void platform_status(ui_status *st)
{
    static uint64_t last;
    static int wifi = -1, bat = -1, hour = -1, minute = -1;
    uint64_t now = plat_now_us();
    if (last == 0 || now - last > 2000000u) {
        SceNetApctlInfo info;
        ScePspDateTime t;
        last = now;
        wifi = sceNetApctlGetInfo(PSP_NET_APCTL_INFO_STRENGTH, &info) == 0 ? info.strength : -1;
        bat = scePowerIsBatteryExist() ? scePowerGetBatteryLifePercent() : -1;
        if (sceRtcGetCurrentClockLocalTime(&t) == 0) hour = t.hour, minute = t.minute;
        scePowerTick(PSP_POWER_TICK_DISPLAY); /* keep the screen on while the shell is up */
    }
    st->wifi_pct = wifi;
    st->battery_pct = bat < 0 || bat > 100 ? -1 : bat;
    st->hour = hour;
    st->minute = minute;
    st->path = NULL;
}

/* What the reconnect is waiting for, shown in the hint bar while the link
 * is down, so a stuck reconnect says where it is stuck. */
static char link_why[40];
static uint64_t join_started; /* 0: no join in progress */

#define WIFI_JOIN_STALL_US (20u * 1000u * 1000u)

/* Wi-Fi without blocking or printing: 0 when there is an IP address;
 * otherwise starts or restarts joining and returns -1 so the caller polls
 * again. After the WLAN switch is toggled the stack can report an error, or
 * sit in a join that never finishes, so both restart the join. */
static int wifi_poll(const deck_config *cfg)
{
    int state = PSP_NET_APCTL_STATE_DISCONNECTED;
    uint64_t now = plat_now_us();
    if (!sceWlanGetSwitchState()) {
        snprintf(link_why, sizeof link_why, "WLAN SWITCH OFF");
        join_started = 0;
        return -1;
    }
    if (sceNetApctlGetState(&state) < 0) state = PSP_NET_APCTL_STATE_DISCONNECTED;
    if (state == PSP_NET_APCTL_STATE_GOT_IP) {
        join_started = 0;
        return 0;
    }
    /* A join just started can still read DISCONNECTED for a moment: give it
     * 3 s before treating DISCONNECTED as "the join failed". */
    if (join_started == 0 || now - join_started > WIFI_JOIN_STALL_US ||
        (state == PSP_NET_APCTL_STATE_DISCONNECTED && now - join_started > 3000000u)) {
        sceNetApctlDisconnect();
        int rc = sceNetApctlConnect(wifi_profile > 0 ? wifi_profile : cfg->profile);
        join_started = now;
        if (rc < 0) snprintf(link_why, sizeof link_why, "WIFI JOIN FAILED %08X", (unsigned)rc);
        else snprintf(link_why, sizeof link_why, "WIFI JOINING");
        return -1;
    }
    snprintf(link_why, sizeof link_why, "WIFI %s", apctl_state_name(state));
    for (char *p = link_why; *p; p++)
        if (*p >= 'a' && *p <= 'z') *p = (char)(*p - 'a' + 'A');
    return -1;
}

/* Reconnect backoff, PROTOCOL.md §5: 1 s, 2 s, 4 s, then every 10 s at most. */
static uint64_t backoff_us(int attempt)
{
    uint64_t s = attempt < 4 ? 1u << attempt : 10u;
    return (s > 10 ? 10 : s) * 1000000u;
}

/* The deck: AGENTS (home) and TERM over one encrypted connection, until
 * the user leaves for the menu. A dropped link is retried in the background;
 * the shell keeps running on the hub and RESUME brings it back, and the
 * AGENTS view is reopened (the hub resends its state). Leaving does not
 * hang up the shell either: coming back within session_ttl resumes it. */
static agents_client agents_;
static int deck_ready; /* term_/agents_ initialised (kept across visits) */
static int term_opened;

static int deck_start(int fd_ok)
{
    if (!fd_ok) return -1;
    if (!deck_ready) {
        tc_init(&term_, &link_, 1);
        ac_init(&agents_, &link_, 2);
        deck_ready = 1;
    }
    /* RESUME must be the first message of a connection. */
    if (term_opened && tc_resume(&term_) != TC_OK) return -1;
    return ac_open(&agents_) == AC_OK ? 0 : -1;
}

static void run_deck(const deck_config *cfg)
{
    /* Draw through the cached VRAM mapping and write the cache back once per
     * frame: much cheaper than uncached pixel stores. */
    uint32_t *vram = (uint32_t *)(0x40000000u | (uint32_t)sceGeEdramGetAddr()); /* uncached: for the display */
    uint32_t *fb = (uint32_t *)((uint32_t)vram & ~0x40000000u);                  /* cached: for drawing */
    int fd = -1, link = LINK_DOWN, attempt = 0, tab = TAB_AGENTS;
    unsigned held = 0, repeat_mask = BTN_UP | BTN_DOWN | BTN_LEFT | BTN_RIGHT | BTN_SQUARE;
    uint64_t held_since = 0, last_repeat = 0, retry_at = 0;
    uint64_t last_rx = 0, last_wifi_check = 0; /* liveness: a dead Wi-Fi link raises no socket error */
    uint64_t last_wifi_poll = 0;
    int wifi_ok = 0;
    uint32_t seen_notice = 0;

    if (connect_secure(cfg, &fd, 0) != 0) return;
    if (deck_start(1) != 0) goto out;
    link = LINK_UP;
    last_rx = plat_now_us();
    seen_notice = agents_.notice_seq;
    sceDisplaySetFrameBuf(vram, FB_STRIDE, PSP_DISPLAY_PIXEL_FORMAT_8888, PSP_DISPLAY_SETBUF_NEXTFRAME);
    render_init(&rend_);

    for (;;) {
        uint64_t now = plat_now_us();

        /* Network: hand every frame to both tabs (each takes its channel). */
        while (link == LINK_UP) {
            int rc = deck_poll(&link_, 0);
            if (rc == 0) break;
            size_t n;
            if (rc < 0 || deck_recv_frame(&link_, &n) != 0 ||
                tc_on_frame(&term_, link_.rx, n, n + 2 + DECK_TAG_SIZE) != TC_OK ||
                ac_on_frame(&agents_, link_.rx, n) != AC_OK) {
                link = LINK_LOST;
                break;
            }
            last_rx = plat_now_us();
            rng_mix_u64(last_rx);
        }
        /* Keepalive and RTT for both tabs live in the term client. */
        if (link == LINK_UP && tc_tick(&term_) != TC_OK) link = LINK_LOST;
        /* With WLAN switched off (or out of range) the socket just goes quiet:
         * no error ever comes back. Treat a lost IP, or 15 s without a frame
         * (the term client PINGs every 5 s), as a lost link and reconnect. */
        if (link == LINK_UP && now - last_wifi_check > 500000u) {
            int state = 0;
            last_wifi_check = now;
            if (!sceWlanGetSwitchState() || sceNetApctlGetState(&state) < 0 || state != PSP_NET_APCTL_STATE_GOT_IP)
                link = LINK_LOST;
        }
        /* Fresh clock: last_rx is stamped after `now` was read at the top of
         * the loop, and now - last_rx would wrap (unsigned) to a huge value. */
        if (link == LINK_UP) {
            uint64_t t = plat_now_us();
            if (t > last_rx && t - last_rx > (uint64_t)DECK_IDLE_TIMEOUT_MS * 1000u) link = LINK_LOST;
        }

        /* Lost: drop the socket, retry with backoff, resume. */
        if (link == LINK_LOST && fd >= 0) {
            tcp_close(fd);
            deck_link_wipe(&link_);
            fd = -1;
            attempt = 0;
            retry_at = now + backoff_us(0);
            wifi_ok = 0;
            snprintf(link_why, sizeof link_why, "LINK LOST");
        }
        /* Wi-Fi is checked every 0.5 s (cheap, never blocks); only the hub
         * connection, which can block for seconds, waits for the backoff.
         * When Wi-Fi comes back the hub is tried at once. */
        if (link == LINK_LOST && now - last_wifi_poll > 500000u) {
            int was_ok = wifi_ok;
            last_wifi_poll = now;
            wifi_ok = wifi_poll(cfg) == 0;
            if (wifi_ok && !was_ok) retry_at = now;
        }
        if (link == LINK_LOST && wifi_ok && now >= retry_at) {
            /* Show "connecting" before the attempt, which can block for a few
             * seconds (connect timeout, handshake). */
            ui_status st;
            memset(&st, 0, sizeof st);
            platform_status(&st);
            st.link = LINK_CONNECTING;
            snprintf(link_why, sizeof link_why, "CONNECTING TO HUB");
            if (tab == TAB_TERM) tc_compose(&term_, &frame_, &st);
            else ac_compose(&agents_, &frame_, &st);
            ui_hint_bar(&frame_, link_why, NULL);
            if (render_frame(&rend_, fb, FB_STRIDE, &frame_)) sceKernelDcacheWritebackAll();
            if (connect_secure(cfg, &fd, 1) != 0) {
                snprintf(link_why, sizeof link_why, "HUB NOT REACHABLE (TRY %d)", attempt + 1);
            } else if (deck_start(1) != 0) {
                snprintf(link_why, sizeof link_why, "RESUME FAILED (TRY %d)", attempt + 1);
            } else {
                link = LINK_UP;
                last_rx = plat_now_us();
            }
            if (link != LINK_UP) {
                if (fd >= 0) tcp_close(fd), deck_link_wipe(&link_);
                fd = -1;
                attempt++;
            }
            now = plat_now_us();
            retry_at = now + backoff_us(attempt);
        }

        /* Buttons: edges, plus auto-repeat for the d-pad and backspace. */
        unsigned now_b = read_buttons(), pressed = now_b & ~held;
        if (pressed) {
            held_since = now;
            rng_mix_u64(now);
        } else if ((now_b & repeat_mask) && now - held_since > 400000u && now - last_repeat > 70000u) {
            pressed = now_b & repeat_mask;
            last_repeat = now;
        }
        held = now_b;
        if (link == LINK_UP) {
            if (tab == TAB_AGENTS) {
                /* Called every frame: the prod hold needs the held state. */
                int rc = ac_on_buttons(&agents_, pressed, now_b);
                if (rc == AC_LEAVE) break;
                if (rc == AC_ERROR) link = LINK_LOST;
                if (rc == AC_TO_TERM) {
                    tab = TAB_TERM;
                    if (!term_opened) {
                        term_opened = 1;
                        if (tc_open(&term_) != TC_OK) link = LINK_LOST;
                    }
                }
            } else if (pressed) {
                int rc = tc_on_buttons(&term_, pressed);
                if (rc == TC_LEAVE) tab = TAB_AGENTS; /* ○ with the keyboard hidden */
                if (rc == TC_ERROR) link = LINK_LOST;
            }
        } else if (pressed & BTN_CIRCLE) {
            break; /* give up on the link; the hub keeps the shell for session_ttl */
        } else if (pressed & BTN_CROSS) {
            retry_at = now; /* retry now, rejoining Wi-Fi too */
            join_started = 0;
            last_wifi_poll = 0;
        }

        /* Agent notices also show in TERM. */
        if (agents_.notice_seq != seen_notice) {
            seen_notice = agents_.notice_seq;
            if (tab == TAB_TERM) tc_notice(&term_, agents_.notice);
        }

        ui_status st;
        memset(&st, 0, sizeof st);
        platform_status(&st);
        st.link = link;
        st.rtt_ms = term_.rtt_ms;
        if (tab == TAB_TERM) {
            term_.badge = ac_badge(&agents_);
            tc_compose(&term_, &frame_, &st);
        } else {
            ac_compose(&agents_, &frame_, &st);
        }
        if (link != LINK_UP) {
            char hint[96]; /* the hint bar shows the first 60 */
            snprintf(hint, sizeof hint, "%s  \x87RETRY NOW \x83LEAVE", link_why);
            ui_hint_bar(&frame_, hint, NULL);
        }
        if (render_frame(&rend_, fb, FB_STRIDE, &frame_)) sceKernelDcacheWritebackAll();
        sceDisplayWaitVblankStart();
    }
out:
    if (fd >= 0) tcp_close(fd); /* no CLOSE: the hub keeps the shell for session_ttl */
    deck_link_wipe(&link_);
}

/* ---- menu ---- */

enum { ACT_EXIT, ACT_DECK, ACT_SECURE, ACT_PLAIN, ACT_SELFTEST };

static int wait_action(const deck_config *cfg, int net_ok)
{
    SceCtrlData pad;
    unsigned prev = ~0u;
    int can_secure = net_ok && have_key && selftest_failures == 0;
    int can_plain = net_ok && cfg && cfg->bench_port;
    color(COL_TEXT);
    say("\n");
    if (can_secure) {
        say("X: DECK (agents + shell) on the hub %s:%u\n", cfg->host, (unsigned)cfg->port);
        say("TRIANGLE: encrypted bench\n");
    }
    if (can_plain) say("SQUARE: plaintext bench (%s:%u, LAN only)\n", cfg->host, (unsigned)cfg->bench_port);
    say("SELECT: run self-test again    O: exit\n");
    for (;;) {
        sceCtrlReadBufferPositive(&pad, 1);
        unsigned pressed = pad.Buttons & ~prev;
        prev = pad.Buttons;
        if (pressed) rng_mix_u64(plat_now_us() ^ (uint64_t)pad.Lx << 48 ^ (uint64_t)pad.Ly << 56);
        if ((pressed & PSP_CTRL_CROSS) && can_secure) return ACT_DECK;
        if ((pressed & PSP_CTRL_TRIANGLE) && can_secure) return ACT_SECURE;
        if ((pressed & PSP_CTRL_SQUARE) && can_plain) return ACT_PLAIN;
        if (pressed & PSP_CTRL_SELECT) return ACT_SELFTEST;
        if (pressed & PSP_CTRL_CIRCLE) return ACT_EXIT;
        sceKernelDelayThread(20 * 1000);
    }
}

static void title(void)
{
    pspDebugScreenClear();
    color(COL_ACCENT);
    say("DECK  shell + net bench + crypto self-test (M3-M6)\n\n");
}

int main(int argc, char **argv)
{
    char err[96];
    deck_config cfg;

    pspDebugScreenInit();
    int thid = sceKernelCreateThread("callbacks", callback_thread, 0x11, 0xFA0, 0, NULL);
    if (thid >= 0) sceKernelStartThread(thid, 0, NULL);
    sceCtrlSetSamplingCycle(0);
    sceCtrlSetSamplingMode(PSP_CTRL_MODE_ANALOG);
    set_base_dir(argc > 0 ? argv[0] : NULL);
    title();

    entropy_boot();
    run_selftest();

    int have_cfg = load_config(&cfg, err, sizeof err) == 0;
    if (!have_cfg) status(COL_ERR, "error", err);
    if (have_cfg) load_key();
    int net_ok = have_cfg && net_init(err, sizeof err) == 0;
    if (have_cfg && !net_ok) status(COL_ERR, "error", err);
    if (selftest_failures) status(COL_ERR, "error", "self-test failed: encrypted link disabled");

    for (;;) {
        int act = wait_action(have_cfg ? &cfg : NULL, net_ok);
        if (act == ACT_EXIT) break;
        title();
        if (act == ACT_SELFTEST) {
            run_selftest();
            continue;
        }
        if (ensure_wifi(&cfg) != 0) continue;
        entropy_jitter(64);
        if (act == ACT_DECK) {
            run_deck(&cfg);
            pspDebugScreenInit(); /* the debug screen redraws over the grid */
            title();
            continue;
        }
        run_bench(&cfg, act == ACT_SECURE);
    }
    crypto_wipe(psk, sizeof psk);
    sceKernelExitGame();
    return 0;
}
