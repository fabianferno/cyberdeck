/* Host build of the PSP bench client: same proto.c / bench.c / net_tcp.c /
 * rng.c, POSIX clock and /dev/urandom instead of the PSP's. Used by the Go
 * integration tests (hub/server: encrypted, tools/benchhub: plaintext) and
 * handy for trying the bench from a laptop:
 *
 *   host_bench -k deck.key <ip> <port> [bytes-per-run]   encrypted, real hub
 *   host_bench <ip> <port> [bytes-per-run]               plaintext, benchhub only
 */
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>

#include "bench.h"
#include "net_tcp.h"
#include "rng.h"

uint64_t plat_now_us(void)
{
    struct timespec ts;
    clock_gettime(CLOCK_MONOTONIC, &ts);
    return (uint64_t)ts.tv_sec * 1000000u + (uint64_t)ts.tv_nsec / 1000u;
}

static int read_file(const char *path, uint8_t *out, size_t want)
{
    FILE *f = fopen(path, "rb");
    if (!f) return -1;
    size_t n = fread(out, 1, want, f);
    int extra = fgetc(f) != EOF;
    fclose(f);
    return n == want && !extra ? 0 : -1;
}

static deck_link link_;

int main(int argc, char **argv)
{
    uint8_t psk[DECK_PSK_SIZE], seed[DECK_SEED_SIZE], os_random[32];
    const char *key_file = NULL;
    if (argc > 2 && strcmp(argv[1], "-k") == 0) {
        key_file = argv[2];
        argv += 2;
        argc -= 2;
    }
    if (argc < 3) {
        fprintf(stderr, "usage: host_bench [-k deck.key] <ip> <port> [bytes-per-run]\n");
        return 2;
    }
    uint32_t bytes = argc > 3 ? (uint32_t)strtoul(argv[3], NULL, 10) : 131072;
    if (key_file && read_file(key_file, psk, sizeof psk) != 0) {
        fprintf(stderr, "%s: key must be exactly 32 bytes\n", key_file);
        return 2;
    }
    int fd = tcp_connect(argv[1], (uint16_t)atoi(argv[2]), TCP_CONNECT_TIMEOUT_MS);
    if (fd < 0) {
        fprintf(stderr, "connect failed\n");
        return 1;
    }
    if (key_file) {
        FILE *f = fopen("/dev/urandom", "rb");
        if (!f || fread(os_random, 1, sizeof os_random, f) != sizeof os_random) {
            fprintf(stderr, "no /dev/urandom\n");
            return 1;
        }
        fclose(f);
        rng_mix(os_random, sizeof os_random);
        rng_mix_u64(plat_now_us());
        rng_bytes(seed, sizeof seed);
        uint64_t t0 = plat_now_us();
        if (deck_handshake(&link_, fd, psk, seed) != 0) {
            fprintf(stderr, "handshake failed\n");
            return 1;
        }
        printf("encrypted link up, handshake %u.%u ms\n", (unsigned)((plat_now_us() - t0) / 1000),
               (unsigned)((plat_now_us() - t0) % 1000 / 100));
    } else {
        deck_link_init_plain(&link_, fd);
    }

    bench_result r;
    char text[1024];
    if (bench_run(&link_, bytes, &r, NULL) != 0) {
        fprintf(stderr, "bench failed: %s\n", r.error);
        return 1;
    }
    bench_format(&r, text, sizeof text);
    fputs(text, stdout);
    tcp_close(fd);
    deck_link_wipe(&link_);
    return 0;
}
