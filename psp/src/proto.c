#include "proto.h"

#include <string.h>
#include <sys/socket.h>
#include <sys/types.h>

uint16_t deck_le16(const uint8_t *p) { return (uint16_t)(p[0] | p[1] << 8); }

uint32_t deck_le32(const uint8_t *p)
{
    return (uint32_t)p[0] | (uint32_t)p[1] << 8 | (uint32_t)p[2] << 16 | (uint32_t)p[3] << 24;
}

static void put_le16(uint8_t *p, uint16_t v)
{
    p[0] = (uint8_t)v;
    p[1] = (uint8_t)(v >> 8);
}

static void put_le32(uint8_t *p, uint32_t v)
{
    put_le16(p, (uint16_t)v);
    put_le16(p + 2, (uint16_t)(v >> 16));
}

void deck_link_init(deck_link *l, int fd)
{
    l->fd = fd;
    l->tx_len = 0;
    l->tx_overflow = 0;
}

void deck_put(deck_link *l, uint8_t type, uint8_t chan, const uint8_t *payload, size_t n)
{
    if (n > 0xFFFF || l->tx_len + 4 + n > DECK_TX_MAX) {
        l->tx_overflow = 1;
        return;
    }
    uint8_t *p = l->tx + 2 + l->tx_len;
    p[0] = type;
    p[1] = chan;
    put_le16(p + 2, (uint16_t)n);
    if (n) memcpy(p + 4, payload, n);
    l->tx_len += 4 + n;
}

void deck_put_ping(deck_link *l, uint8_t chan, uint32_t t)
{
    uint8_t b[4];
    put_le32(b, t);
    deck_put(l, DECK_PING, chan, b, sizeof b);
}

void deck_put_open(deck_link *l, uint8_t chan, uint8_t kind) { deck_put(l, DECK_OPEN, chan, &kind, 1); }

void deck_put_close(deck_link *l, uint8_t chan) { deck_put(l, DECK_CLOSE, chan, NULL, 0); }

void deck_put_bench_req(deck_link *l, uint8_t chan, uint32_t bytes, uint16_t chunk)
{
    uint8_t b[6];
    put_le32(b, bytes);
    put_le16(b + 4, chunk);
    deck_put(l, DECK_BENCH_REQ, chan, b, sizeof b);
}

static int write_all(int fd, const uint8_t *p, size_t n)
{
    while (n > 0) {
        ssize_t k = send(fd, p, n, 0);
        if (k <= 0) return -1;
        p += k;
        n -= (size_t)k;
    }
    return 0;
}

static int read_all(int fd, uint8_t *p, size_t n)
{
    while (n > 0) {
        ssize_t k = recv(fd, p, n, 0);
        if (k <= 0) return -1;
        p += k;
        n -= (size_t)k;
    }
    return 0;
}

int deck_flush(deck_link *l)
{
    int bad = l->tx_overflow;
    size_t n = l->tx_len;
    l->tx_len = 0;
    l->tx_overflow = 0;
    if (bad) return -1;
    put_le16(l->tx, (uint16_t)n);
    return write_all(l->fd, l->tx, 2 + n); /* one send per frame */
}

int deck_recv_frame(deck_link *l, size_t *plain_len)
{
    uint8_t hdr[2];
    if (read_all(l->fd, hdr, 2) != 0) return -1;
    size_t n = deck_le16(hdr);
    if (n > DECK_PLAIN_MAX) return -1;
    if (read_all(l->fd, l->rx, n) != 0) return -1;
    *plain_len = n;
    return 0;
}

int deck_next_msg(const uint8_t *plain, size_t plain_len, size_t *off, deck_msg *m)
{
    if (*off == plain_len) return 0;
    if (plain_len - *off < 4) return -1;
    const uint8_t *p = plain + *off;
    size_t n = deck_le16(p + 2);
    if (plain_len - *off - 4 < n) return -1;
    m->type = p[0];
    m->chan = p[1];
    m->len = (uint16_t)n;
    m->payload = p + 4;
    *off += 4 + n;
    return 1;
}
