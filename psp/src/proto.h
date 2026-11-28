/* psp-deck wire protocol, C side. Must stay byte-for-byte compatible with
 * hub/proto (Go); see docs/PROTOCOL.md. Portable C99: no PSP headers here, so
 * the same code is tested on the host.
 *
 * M3 state: message packing/parsing and PLAINTEXT framing only (for the LAN
 * bench against tools/benchhub). M4 adds the handshake and AEAD framing. */
#ifndef DECK_PROTO_H
#define DECK_PROTO_H

#include <stddef.h>
#include <stdint.h>

enum {
    DECK_PING = 0x01,
    DECK_PONG = 0x02,
    DECK_ACK = 0x03,
    DECK_OPEN = 0x10,
    DECK_CLOSE = 0x11,
    DECK_NOTIFY = 0x50,
    DECK_BENCH_REQ = 0x60,
    DECK_BENCH_DATA = 0x61,
    DECK_BENCH_DONE = 0x62,
};

enum { DECK_KIND_TERM = 1, DECK_KIND_AGENTS, DECK_KIND_CHAT, DECK_KIND_LOGS, DECK_KIND_BENCH };

/* Largest frame plaintext this client accepts. A 60x34 SCREEN_FULL is 4,088
 * bytes with its header; the bench uses chunks up to 4,096. */
#define DECK_PLAIN_MAX 8192
#define DECK_TX_MAX 512

typedef struct {
    uint8_t type;
    uint8_t chan;
    uint16_t len;
    const uint8_t *payload; /* points into the frame buffer */
} deck_msg;

/* One TCP connection. All buffers are fixed; nothing here allocates. */
typedef struct {
    int fd;
    size_t tx_len; /* bytes of packed messages queued in tx */
    int tx_overflow;
    uint8_t tx[2 + DECK_TX_MAX];
    uint8_t rx[DECK_PLAIN_MAX];
} deck_link;

void deck_link_init(deck_link *l, int fd);

/* Queue one message (type | chan | plen u16 | payload) for the next frame. */
void deck_put(deck_link *l, uint8_t type, uint8_t chan, const uint8_t *payload, size_t n);
void deck_put_ping(deck_link *l, uint8_t chan, uint32_t t);
void deck_put_open(deck_link *l, uint8_t chan, uint8_t kind);
void deck_put_close(deck_link *l, uint8_t chan);
void deck_put_bench_req(deck_link *l, uint8_t chan, uint32_t bytes, uint16_t chunk);

/* Send everything queued as one frame. 0 on success, -1 on error. */
int deck_flush(deck_link *l);

/* Read one frame into l->rx. 0 on success, -1 on I/O error or oversize frame. */
int deck_recv_frame(deck_link *l, size_t *plain_len);

/* Iterate the messages of a frame: 1 = message returned, 0 = end, -1 = malformed. */
int deck_next_msg(const uint8_t *plain, size_t plain_len, size_t *off, deck_msg *m);

uint16_t deck_le16(const uint8_t *p);
uint32_t deck_le32(const uint8_t *p);

#endif
