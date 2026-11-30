#ifndef DECK_CONFIG_H
#define DECK_CONFIG_H

#include <stddef.h>
#include <stdint.h>

/* deck.cfg, next to EBOOT.PBP. Plain "key=value" lines; '#' starts a comment.
 *
 *   host=192.168.1.20   hub IPv4 address (required)
 *   port=7878           hub TCP port (encrypted; needs deck.key)
 *   bench_port=7879     optional: plaintext tools/benchhub on the same host (LAN only)
 *   profile=1           which saved PSP network connection to use (1 = first)
 */
typedef struct {
    char host[16];
    uint16_t port;
    uint16_t bench_port; /* 0 = not configured */
    int profile;
} deck_config;

/* Parses config text. Returns 0, or -1 with a message in err. */
int config_parse(const char *text, size_t len, deck_config *cfg, char *err, size_t err_cap);

#endif
