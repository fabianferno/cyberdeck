/* psp-deck, milestone 3: network bench.
 *
 * Joins Wi-Fi using a saved PSP network connection, connects to the plaintext
 * bench server (tools/benchhub) named in deck.cfg, measures RTT and throughput
 * at several chunk sizes, shows the numbers and appends them to bench.txt.
 *
 * This build talks plaintext to a LAN test server only. The real hub link is
 * always encrypted (M4).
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

#include "bench.h"
#include "config.h"
#include "net_tcp.h"

PSP_MODULE_INFO("DECK", 0, 0, 3);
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

static deck_link link_;     /* fixed buffers: keep off the stack */
static char report[1024];
static char base_dir[128];  /* directory of EBOOT.PBP, with trailing slash */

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

static void save_report(const deck_config *cfg, const char *ip, int strength)
{
    FILE *f = open_in_base("bench.txt", "a");
    if (!f) {
        status(COL_WARN, "warn", "could not write bench.txt");
        return;
    }
    fprintf(f, "--- psp %s -> %s:%u  signal %d%%  %u bytes/run  plaintext\n%s\n", ip, cfg->host,
            (unsigned)cfg->port, strength, (unsigned)BENCH_BYTES, report);
    fclose(f);
    status(COL_DIM, "saved", "bench.txt");
}

static void run_bench(const deck_config *cfg)
{
    char line[80];
    SceNetApctlInfo info;
    char ip[16] = "?";
    int strength = -1;
    if (sceNetApctlGetInfo(PSP_NET_APCTL_INFO_IP, &info) == 0) snprintf(ip, sizeof ip, "%s", info.ip);
    if (sceNetApctlGetInfo(PSP_NET_APCTL_INFO_STRENGTH, &info) == 0) strength = info.strength;

    snprintf(line, sizeof line, "%s:%u  (psp %s, signal %d%%)", cfg->host, (unsigned)cfg->port, ip, strength);
    status(COL_DIM, "hub", line);

    int fd = tcp_connect(cfg->host, cfg->port);
    if (fd < 0) {
        status(COL_ERR, "error", "TCP connect failed: is benchhub running and reachable?");
        return;
    }
    deck_link_init(&link_, fd);

    bench_result r;
    int rc = bench_run(&link_, BENCH_BYTES, &r, progress);
    tcp_close(fd);
    if (rc != 0) {
        status(COL_ERR, "error", r.error);
        return;
    }
    bench_format(&r, report, sizeof report);
    color(COL_ACCENT);
    say("\n%s\n", report);
    save_report(cfg, ip, strength);
}

/* Blocks until X (returns 1) or O (returns 0) is pressed. */
static int wait_again(void)
{
    SceCtrlData pad;
    unsigned prev = ~0u;
    color(COL_TEXT);
    say("\nX: run again    O: exit\n");
    for (;;) {
        sceCtrlReadBufferPositive(&pad, 1);
        unsigned pressed = pad.Buttons & ~prev;
        prev = pad.Buttons;
        if (pressed & PSP_CTRL_CROSS) return 1;
        if (pressed & PSP_CTRL_CIRCLE) return 0;
        sceKernelDelayThread(20 * 1000);
    }
}

static void title(void)
{
    pspDebugScreenClear();
    color(COL_ACCENT);
    say("DECK  net bench (M3, plaintext LAN test)\n\n");
}

int main(int argc, char **argv)
{
    char err[96];
    deck_config cfg;

    pspDebugScreenInit();
    int thid = sceKernelCreateThread("callbacks", callback_thread, 0x11, 0xFA0, 0, NULL);
    if (thid >= 0) sceKernelStartThread(thid, 0, NULL);
    sceCtrlSetSamplingCycle(0);
    sceCtrlSetSamplingMode(PSP_CTRL_MODE_DIGITAL);
    set_base_dir(argc > 0 ? argv[0] : NULL);
    title();

    int ready = 0;
    if (load_config(&cfg, err, sizeof err) != 0 || net_init(err, sizeof err) != 0) {
        status(COL_ERR, "error", err);
    } else {
        ready = 1;
    }

    while (ready) {
        int state = 0;
        sceNetApctlGetState(&state);
        if (state != PSP_NET_APCTL_STATE_GOT_IP && wifi_connect(cfg.profile, err, sizeof err) != 0) {
            status(COL_ERR, "error", err);
            sceNetApctlDisconnect();
        } else {
            run_bench(&cfg);
        }
        if (!wait_again()) break;
        title();
    }
    if (!ready) {
        color(COL_TEXT);
        say("\nO: exit\n");
        SceCtrlData pad;
        do {
            sceCtrlReadBufferPositive(&pad, 1);
            sceKernelDelayThread(20 * 1000);
        } while (!(pad.Buttons & PSP_CTRL_CIRCLE));
    }
    sceKernelExitGame();
    return 0;
}
