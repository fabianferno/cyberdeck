/* psp-deck, milestones 3-4: network bench over the encrypted link.
 *
 * On start: runs the crypto/protocol self-test (the Go-generated vectors, on
 * device), times the crypto, loads deck.cfg and deck.key, and joins Wi-Fi
 * using a saved PSP network connection. Then:
 *
 *   X       encrypted bench against the real hub (host:port, needs deck.key)
 *   SQUARE  plaintext bench against tools/benchhub (host:bench_port, LAN only)
 *   TRIANGLE  run the self-test again
 *   O       exit
 *
 * Results are shown and appended to bench.txt next to EBOOT.PBP.
 */
#include <pspctrl.h>
#include <pspdebug.h>
#include <pspkernel.h>
#include <pspnet.h>
#include <pspnet_apctl.h>
#include <pspnet_inet.h>
#include <psppower.h>
#include <psputility.h>
#include <pspwlan.h>
#include <stdio.h>
#include <string.h>
#include <time.h>

#include "bench.h"
#include "config.h"
#include "monocypher.h"
#include "net_tcp.h"
#include "rng.h"
#include "selftest.h"

PSP_MODULE_INFO("DECK", 0, 0, 4);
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

static deck_link link_;    /* fixed buffers: keep off the stack */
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
        status(COL_WARN, "key", "deck.key not found: encrypted bench disabled");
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
 * and (later) Wi-Fi join timing, button-press timing and network arrival
 * times. See rng.h for why this is acceptable. */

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

/* Joins the saved network connection `profile` and waits for an IP address. */
static int wifi_connect(int profile, char *err, size_t err_cap)
{
    if (!sceWlanGetSwitchState()) {
        snprintf(err, err_cap, "WLAN switch is off");
        return -1;
    }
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
    int strength = -1;
    uint16_t port = secure ? cfg->port : cfg->bench_port;
    if (sceNetApctlGetInfo(PSP_NET_APCTL_INFO_IP, &info) == 0) snprintf(ip, sizeof ip, "%s", info.ip);
    if (sceNetApctlGetInfo(PSP_NET_APCTL_INFO_STRENGTH, &info) == 0) strength = info.strength;

    snprintf(line, sizeof line, "%s:%u %s (psp %s, signal %d%%)", cfg->host, (unsigned)port,
             secure ? "encrypted" : "PLAINTEXT", ip, strength);
    status(COL_DIM, "hub", line);

    int fd = tcp_connect(cfg->host, port);
    rng_mix_u64(plat_now_us());
    if (fd < 0) {
        status(COL_ERR, "error", secure ? "TCP connect failed: is the hub running and reachable?"
                                        : "TCP connect failed: is benchhub running and reachable?");
        return;
    }
    if (secure) {
        uint8_t seed[DECK_SEED_SIZE];
        rng_bytes(seed, sizeof seed);
        uint64_t t0 = plat_now_us();
        int rc = deck_handshake(&link_, fd, psk, seed);
        crypto_wipe(seed, sizeof seed);
        rng_mix_u64(plat_now_us()); /* network arrival time */
        if (rc != 0) {
            tcp_close(fd);
            deck_link_wipe(&link_);
            status(COL_ERR, "error", "handshake failed: wrong deck.key, or port is not the hub");
            return;
        }
        uint32_t us = (uint32_t)(plat_now_us() - t0);
        snprintf(line, sizeof line, "handshake %u.%u ms (incl. 1 RTT)", (unsigned)(us / 1000),
                 (unsigned)(us % 1000 / 100));
        status(COL_ACCENT, "link", line);
    } else {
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

enum { ACT_EXIT, ACT_SECURE, ACT_PLAIN, ACT_SELFTEST };

static int wait_action(const deck_config *cfg, int net_ok)
{
    SceCtrlData pad;
    unsigned prev = ~0u;
    int can_secure = net_ok && have_key && selftest_failures == 0;
    int can_plain = net_ok && cfg && cfg->bench_port;
    color(COL_TEXT);
    say("\n");
    if (can_secure) say("X: encrypted bench (%s:%u)\n", cfg->host, (unsigned)cfg->port);
    if (can_plain) say("SQUARE: plaintext bench (%s:%u, LAN only)\n", cfg->host, (unsigned)cfg->bench_port);
    say("TRIANGLE: run self-test again    O: exit\n");
    for (;;) {
        sceCtrlReadBufferPositive(&pad, 1);
        unsigned pressed = pad.Buttons & ~prev;
        prev = pad.Buttons;
        if (pressed) rng_mix_u64(plat_now_us() ^ (uint64_t)pad.Lx << 48 ^ (uint64_t)pad.Ly << 56);
        if ((pressed & PSP_CTRL_CROSS) && can_secure) return ACT_SECURE;
        if ((pressed & PSP_CTRL_SQUARE) && can_plain) return ACT_PLAIN;
        if (pressed & PSP_CTRL_TRIANGLE) return ACT_SELFTEST;
        if (pressed & PSP_CTRL_CIRCLE) return ACT_EXIT;
        sceKernelDelayThread(20 * 1000);
    }
}

static void title(void)
{
    pspDebugScreenClear();
    color(COL_ACCENT);
    say("DECK  net bench + crypto self-test (M3/M4)\n\n");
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
        int state = 0;
        sceNetApctlGetState(&state);
        if (state != PSP_NET_APCTL_STATE_GOT_IP && wifi_connect(cfg.profile, err, sizeof err) != 0) {
            status(COL_ERR, "error", err);
            sceNetApctlDisconnect();
            continue;
        }
        entropy_jitter(64);
        run_bench(&cfg, act == ACT_SECURE);
    }
    crypto_wipe(psk, sizeof psk);
    sceKernelExitGame();
    return 0;
}
