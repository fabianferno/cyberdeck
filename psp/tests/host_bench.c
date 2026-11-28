/* Host build of the PSP bench client: same proto.c / bench.c / net_tcp.c,
 * POSIX clock instead of the PSP's. Used by the Go integration test in
 * tools/benchhub and handy for trying the bench from the Mac:
 *
 *   host_bench <ip> <port> [bytes-per-run]
 */
#include <stdio.h>
#include <stdlib.h>
#include <time.h>

#include "bench.h"
#include "net_tcp.h"

uint64_t plat_now_us(void)
{
    struct timespec ts;
    clock_gettime(CLOCK_MONOTONIC, &ts);
    return (uint64_t)ts.tv_sec * 1000000u + (uint64_t)ts.tv_nsec / 1000u;
}

static deck_link link_;

int main(int argc, char **argv)
{
    if (argc < 3) {
        fprintf(stderr, "usage: host_bench <ip> <port> [bytes-per-run]\n");
        return 2;
    }
    uint32_t bytes = argc > 3 ? (uint32_t)strtoul(argv[3], NULL, 10) : 131072;
    int fd = tcp_connect(argv[1], (uint16_t)atoi(argv[2]));
    if (fd < 0) {
        fprintf(stderr, "connect failed\n");
        return 1;
    }
    deck_link_init(&link_, fd);

    bench_result r;
    char text[1024];
    if (bench_run(&link_, bytes, &r, NULL) != 0) {
        fprintf(stderr, "bench failed: %s\n", r.error);
        return 1;
    }
    bench_format(&r, text, sizeof text);
    fputs(text, stdout);
    tcp_close(fd);
    return 0;
}
