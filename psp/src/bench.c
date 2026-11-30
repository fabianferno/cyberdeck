#include "bench.h"

#include <stdio.h>
#include <string.h>

static const uint16_t CHUNKS[] = {128, 256, 512, 1024, 1400, 2048, 4096};
#define N_CHUNKS ((int)(sizeof CHUNKS / sizeof CHUNKS[0]))

static int fail(bench_result *r, const char *why)
{
    snprintf(r->error, sizeof r->error, "%s", why);
    return -1;
}

/* Copies an error NOTIFY's text into r->error. */
static int notify_error(bench_result *r, const deck_msg *m)
{
    size_t n = m->len >= 2 ? m->payload[1] : 0;
    if (n > (size_t)m->len - 2) n = 0;
    if (n > sizeof r->error - 6) n = sizeof r->error - 6;
    memcpy(r->error, "hub: ", 5);
    if (n) memcpy(r->error + 5, m->payload + 2, n);
    r->error[5 + n] = 0;
    return -1;
}

static int ping_once(deck_link *l, bench_result *r, uint32_t stamp, uint32_t *rtt_us)
{
    uint64_t t0 = plat_now_us();
    deck_put_ping(l, 0, stamp);
    if (deck_flush(l) != 0) return fail(r, "send failed");
    for (;;) {
        size_t n, off = 0;
        deck_msg m;
        int rc;
        if (deck_recv_frame(l, &n) != 0) return fail(r, "connection lost");
        while ((rc = deck_next_msg(l->rx, n, &off, &m)) == 1) {
            if (m.type == DECK_PONG && m.len == 4 && deck_le32(m.payload) == stamp) {
                *rtt_us = (uint32_t)(plat_now_us() - t0);
                return 0;
            }
            if (m.type == DECK_NOTIFY) return notify_error(r, &m);
        }
        if (rc < 0) return fail(r, "malformed frame");
    }
}

static int one_run(deck_link *l, bench_result *r, uint32_t bytes, bench_run_result *run)
{
    const uint8_t ch = 1;
    uint64_t t0 = plat_now_us();
    deck_put_open(l, ch, DECK_KIND_BENCH);
    deck_put_bench_req(l, ch, bytes, run->chunk);
    if (deck_flush(l) != 0) return fail(r, "send failed");
    for (;;) {
        size_t n, off = 0;
        deck_msg m;
        int rc;
        if (deck_recv_frame(l, &n) != 0) return fail(r, "connection lost");
        run->frames++;
        while ((rc = deck_next_msg(l->rx, n, &off, &m)) == 1) {
            if (m.type == DECK_BENCH_DATA) {
                if (run->bytes == 0) run->first_us = (uint32_t)(plat_now_us() - t0);
                run->bytes += m.len;
            } else if (m.type == DECK_BENCH_DONE) {
                run->total_us = (uint32_t)(plat_now_us() - t0);
                deck_put_close(l, ch);
                if (deck_flush(l) != 0) return fail(r, "send failed");
                return run->bytes == bytes ? 0 : fail(r, "short bench data");
            } else if (m.type == DECK_NOTIFY) {
                return notify_error(r, &m);
            }
        }
        if (rc < 0) return fail(r, "malformed frame");
    }
}

int bench_run(deck_link *l, uint32_t bytes_per_run, bench_result *r, bench_progress_fn progress)
{
    char step[48];
    uint64_t sum = 0;
    memset(r, 0, sizeof *r);

    if (progress) progress("ping x10");
    for (int i = 0; i < BENCH_PINGS; i++) {
        uint32_t rtt = 0;
        if (ping_once(l, r, (uint32_t)(i + 1), &rtt) != 0) return -1;
        sum += rtt;
        if (i == 0 || rtt < r->rtt_min_us) r->rtt_min_us = rtt;
        if (rtt > r->rtt_max_us) r->rtt_max_us = rtt;
    }
    r->rtt_avg_us = (uint32_t)(sum / BENCH_PINGS);

    for (int i = 0; i < N_CHUNKS && i < BENCH_MAX_RUNS; i++) {
        bench_run_result *run = &r->runs[r->n_runs];
        run->chunk = CHUNKS[i];
        snprintf(step, sizeof step, "bench chunk %u", (unsigned)CHUNKS[i]);
        if (progress) progress(step);
        if (one_run(l, r, bytes_per_run, run) != 0) return -1;
        r->n_runs++;
    }
    return 0;
}

/* tenths of a millisecond, printed as N.N */
#define MS_FMT "%u.%u"
#define MS_ARGS(us) (unsigned)((us) / 1000), (unsigned)((us) % 1000 / 100)

int bench_format(const bench_result *r, char *out, size_t cap)
{
    int n = snprintf(out, cap, "RTT ms  min " MS_FMT "  avg " MS_FMT "  max " MS_FMT "  (%d pings)\n",
                     MS_ARGS(r->rtt_min_us), MS_ARGS(r->rtt_avg_us), MS_ARGS(r->rtt_max_us), BENCH_PINGS);
    n += snprintf(out + n, n < (int)cap ? cap - (size_t)n : 0, "chunk   bytes  frames  first ms  total ms    KB/s\n");
    for (int i = 0; i < r->n_runs; i++) {
        const bench_run_result *x = &r->runs[i];
        /* KB/s with one decimal, in integer maths: bytes * 1e6 / us / 1024 */
        uint64_t kb10 = x->total_us ? (uint64_t)x->bytes * 10000000u / x->total_us / 1024u : 0;
        n += snprintf(out + n, n < (int)cap ? cap - (size_t)n : 0, "%5u %7u %7u %7u.%u %7u.%u %5u.%u\n",
                      (unsigned)x->chunk, (unsigned)x->bytes, (unsigned)x->frames, MS_ARGS(x->first_us),
                      MS_ARGS(x->total_us), (unsigned)(kb10 / 10), (unsigned)(kb10 % 10));
    }
    return n;
}
