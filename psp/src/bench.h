/* Network bench: RTT and throughput at several chunk sizes (M3). */
#ifndef DECK_BENCH_H
#define DECK_BENCH_H

#include <stddef.h>
#include <stdint.h>

#include "proto.h"

#define BENCH_PINGS 10
#define BENCH_MAX_RUNS 8

typedef struct {
    uint16_t chunk;    /* bytes per BENCH_DATA message */
    uint32_t bytes;    /* payload bytes received */
    uint32_t frames;   /* frames received */
    uint32_t first_us; /* request sent -> first data */
    uint32_t total_us; /* request sent -> BENCH_DONE */
} bench_run_result;

typedef struct {
    uint32_t rtt_min_us, rtt_avg_us, rtt_max_us;
    int n_runs;
    bench_run_result runs[BENCH_MAX_RUNS];
    char error[64]; /* set when bench_run fails */
} bench_result;

/* Monotonic microseconds; provided by the platform (PSP or host). */
uint64_t plat_now_us(void);

/* Called between steps so the UI can show progress; may be NULL. */
typedef void (*bench_progress_fn)(const char *step);

/* Runs the whole bench over an open link. 0 on success, -1 with r->error set. */
int bench_run(deck_link *l, uint32_t bytes_per_run, bench_result *r, bench_progress_fn progress);

/* Renders the result as text lines (same text on screen, in bench.txt and on the host). */
int bench_format(const bench_result *r, char *out, size_t cap);

#endif
