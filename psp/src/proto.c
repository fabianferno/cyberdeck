#include "proto.h"

#include <string.h>
#include <sys/select.h>
#include <sys/socket.h>
#include <sys/time.h>
#include <sys/types.h>

#include "monocypher.h"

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

/* ---- handshake ---- */

static const uint8_t ZERO32[32];

void deck_hs_hello(deck_hs *hs, const uint8_t seed[DECK_SEED_SIZE], uint8_t hello[DECK_HELLO_SIZE])
{
    memcpy(hs->priv, seed, 32);
    memcpy(hs->nonce, seed + 32, 16);
    crypto_x25519_public_key(hs->pub, hs->priv);
    hello[0] = 'D';
    hello[1] = 'K';
    hello[2] = 0; /* protocol version */
    memcpy(hello + 3, hs->pub, 32);
    memcpy(hello + 35, hs->nonce, 16);
}

int deck_hs_finish(deck_hs *hs, const uint8_t psk[DECK_PSK_SIZE], const uint8_t welcome[DECK_WELCOME_SIZE],
                   uint8_t confirm_c[DECK_CONFIRM_SIZE], uint8_t k_c2s[32], uint8_t k_s2c[32])
{
    const uint8_t *e_s = welcome, *nonce_s = welcome + 32, *confirm_s = welcome + 48;
    uint8_t dh[32], okm[64], want[16];
    int rc = -1;

    crypto_x25519(dh, hs->priv, e_s);
    crypto_wipe(hs->priv, sizeof hs->priv);
    /* Monocypher does not reject low-order peer keys; Go does. Match it. */
    if (crypto_verify32(dh, ZERO32) == 0) goto out;

    /* okm = BLAKE2b-512(key=PSK, dh || e_c || e_s || nonce_c || nonce_s) */
    crypto_blake2b_ctx ctx;
    crypto_blake2b_keyed_init(&ctx, 64, psk, DECK_PSK_SIZE);
    crypto_blake2b_update(&ctx, dh, 32);
    crypto_blake2b_update(&ctx, hs->pub, 32);
    crypto_blake2b_update(&ctx, e_s, 32);
    crypto_blake2b_update(&ctx, hs->nonce, 16);
    crypto_blake2b_update(&ctx, nonce_s, 16);
    crypto_blake2b_final(&ctx, okm);

    crypto_blake2b_keyed(want, 16, okm + 32, 32, (const uint8_t *)"srv-confirm", 11);
    if (crypto_verify16(want, confirm_s) != 0) goto out;
    crypto_blake2b_keyed(confirm_c, 16, okm, 32, (const uint8_t *)"cli-confirm", 11);
    memcpy(k_c2s, okm, 32);
    memcpy(k_s2c, okm + 32, 32);
    rc = 0;
out:
    crypto_wipe(dh, sizeof dh);
    crypto_wipe(okm, sizeof okm);
    return rc;
}

/* ---- framing ---- */

/* nonce = counter u64 LE, then 16 zero bytes */
static void frame_nonce(uint8_t nonce[24], uint64_t counter)
{
    memset(nonce, 0, 24);
    for (int i = 0; i < 8; i++) nonce[i] = (uint8_t)(counter >> (8 * i));
}

void deck_seal(const uint8_t key[32], uint64_t counter, const uint8_t *plain, size_t n, uint8_t *out)
{
    uint8_t nonce[24];
    frame_nonce(nonce, counter);
    /* Monocypher allows plain and cipher to be the same buffer. Write the
     * ciphertext before the length so an in-place call (out == plain - 2)
     * never overwrites plaintext it has not read yet. */
    crypto_aead_lock(out + 2, out + 2 + n, key, nonce, NULL, 0, plain, n);
    put_le16(out, (uint16_t)(n + DECK_TAG_SIZE));
}

int deck_open(const uint8_t key[32], uint64_t counter, const uint8_t *body, size_t body_len, uint8_t *plain)
{
    uint8_t nonce[24];
    if (body_len < DECK_TAG_SIZE) return -1;
    size_t n = body_len - DECK_TAG_SIZE;
    frame_nonce(nonce, counter);
    return crypto_aead_unlock(plain, body + n, key, nonce, NULL, 0, body, n) == 0 ? 0 : -1;
}

/* ---- socket I/O ---- */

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

/* Waits until fd is readable, at most timeout_ms (0 = forever). */
static int wait_readable(int fd, int timeout_ms)
{
    if (timeout_ms <= 0) return 0;
    fd_set rd;
    struct timeval tv;
    FD_ZERO(&rd);
    FD_SET(fd, &rd);
    tv.tv_sec = timeout_ms / 1000;
    tv.tv_usec = (timeout_ms % 1000) * 1000;
    return select(fd + 1, &rd, NULL, NULL, &tv) == 1 ? 0 : -1;
}

static int read_all(int fd, uint8_t *p, size_t n, int timeout_ms)
{
    while (n > 0) {
        if (wait_readable(fd, timeout_ms) != 0) return -1;
        ssize_t k = recv(fd, p, n, 0);
        if (k <= 0) return -1;
        p += k;
        n -= (size_t)k;
    }
    return 0;
}

/* ---- links ---- */

static void link_reset(deck_link *l, int fd, int secure)
{
    deck_link_wipe(l);
    l->fd = fd;
    l->secure = secure;
    l->dead = 0;
    l->timeout_ms = DECK_IDLE_TIMEOUT_MS;
}

void deck_link_init_plain(deck_link *l, int fd) { link_reset(l, fd, 0); }

void deck_link_wipe(deck_link *l)
{
    crypto_wipe(l, sizeof *l);
    l->fd = -1;
    l->dead = 1;
}

int deck_handshake(deck_link *l, int fd, const uint8_t psk[DECK_PSK_SIZE], const uint8_t seed[DECK_SEED_SIZE])
{
    deck_hs hs;
    uint8_t hello[DECK_HELLO_SIZE], welcome[DECK_WELCOME_SIZE], confirm[DECK_CONFIRM_SIZE];
    int rc = -1;

    link_reset(l, fd, 1);
    l->dead = 1; /* until the handshake completes */
    deck_hs_hello(&hs, seed, hello);
    if (write_all(fd, hello, sizeof hello) != 0) goto out;
    if (read_all(fd, welcome, sizeof welcome, DECK_HANDSHAKE_TIMEOUT_MS) != 0) goto out;
    if (deck_hs_finish(&hs, psk, welcome, confirm, l->k_tx, l->k_rx) != 0) goto out;
    if (write_all(fd, confirm, sizeof confirm) != 0) goto out;
    l->dead = 0;
    l->timeout_ms = DECK_IDLE_TIMEOUT_MS;
    rc = 0;
out:
    crypto_wipe(&hs, sizeof hs);
    if (rc != 0) {
        link_reset(l, fd, 1); /* drop any partial key material */
        l->dead = 1;
    }
    return rc;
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

static void put_u32_msg(deck_link *l, uint8_t type, uint8_t chan, uint32_t v)
{
    uint8_t b[4];
    put_le32(b, v);
    deck_put(l, type, chan, b, sizeof b);
}

void deck_put_ping(deck_link *l, uint8_t chan, uint32_t t) { put_u32_msg(l, DECK_PING, chan, t); }

void deck_put_pong(deck_link *l, uint8_t chan, uint32_t t) { put_u32_msg(l, DECK_PONG, chan, t); }

void deck_put_ack(deck_link *l, uint8_t chan, uint16_t seq)
{
    uint8_t b[2];
    put_le16(b, seq);
    deck_put(l, DECK_ACK, chan, b, sizeof b);
}

void deck_put_resume(deck_link *l, const uint8_t session_id[16]) { deck_put(l, DECK_RESUME, 0, session_id, 16); }

void deck_put_open(deck_link *l, uint8_t chan, uint8_t kind) { deck_put(l, DECK_OPEN, chan, &kind, 1); }

void deck_put_close(deck_link *l, uint8_t chan) { deck_put(l, DECK_CLOSE, chan, NULL, 0); }

void deck_put_input_line(deck_link *l, uint8_t chan, const char *text, size_t n)
{
    uint8_t b[1 + DECK_MAX_INPUT_LINE];
    if (n > DECK_MAX_INPUT_LINE) {
        l->tx_overflow = 1;
        return;
    }
    b[0] = (uint8_t)n;
    if (n) memcpy(b + 1, text, n);
    deck_put(l, DECK_INPUT_LINE, chan, b, 1 + n);
}

void deck_put_input_key(deck_link *l, uint8_t chan, uint8_t key, uint8_t mods)
{
    uint8_t b[2] = {key, mods};
    deck_put(l, DECK_INPUT_KEY, chan, b, sizeof b);
}

void deck_put_bench_req(deck_link *l, uint8_t chan, uint32_t bytes, uint16_t chunk)
{
    uint8_t b[6];
    put_le32(b, bytes);
    put_le16(b + 4, chunk);
    deck_put(l, DECK_BENCH_REQ, chan, b, sizeof b);
}

int deck_flush(deck_link *l)
{
    int bad = l->tx_overflow || l->dead;
    size_t n = l->tx_len;
    l->tx_len = 0;
    l->tx_overflow = 0;
    if (bad) return -1;
    if (!l->secure) {
        put_le16(l->tx, (uint16_t)n);
        if (write_all(l->fd, l->tx, 2 + n) != 0) goto dead;
        return 0;
    }
    if (l->ctr_tx == UINT64_MAX) goto dead; /* never reuse a nonce */
    deck_seal(l->k_tx, l->ctr_tx, l->tx + 2, n, l->tx);
    l->ctr_tx++;
    if (write_all(l->fd, l->tx, 2 + n + DECK_TAG_SIZE) != 0) goto dead; /* one send per frame */
    return 0;
dead:
    l->dead = 1;
    return -1;
}

int deck_recv_frame(deck_link *l, size_t *plain_len)
{
    uint8_t hdr[2];
    if (l->dead || read_all(l->fd, hdr, 2, l->timeout_ms) != 0) goto dead;
    size_t n = deck_le16(hdr);
    if (!l->secure) {
        if (n > DECK_PLAIN_MAX || read_all(l->fd, l->rx, n, l->timeout_ms) != 0) goto dead;
        *plain_len = n;
        return 0;
    }
    if (n < DECK_TAG_SIZE || n > sizeof l->rx || l->ctr_rx == UINT64_MAX) goto dead;
    if (read_all(l->fd, l->rx, n, l->timeout_ms) != 0) goto dead;
    if (deck_open(l->k_rx, l->ctr_rx, l->rx, n, l->rx) != 0) goto dead;
    l->ctr_rx++;
    *plain_len = n - DECK_TAG_SIZE;
    return 0;
dead:
    l->dead = 1;
    return -1;
}

int deck_poll(deck_link *l, int timeout_ms)
{
    if (l->dead) return -1;
    fd_set rd;
    struct timeval tv;
    FD_ZERO(&rd);
    FD_SET(l->fd, &rd);
    tv.tv_sec = timeout_ms / 1000;
    tv.tv_usec = (timeout_ms % 1000) * 1000;
    int rc = select(l->fd + 1, &rd, NULL, NULL, &tv);
    if (rc < 0) {
        l->dead = 1;
        return -1;
    }
    return rc > 0;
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

/* ---- agent messages ---- */

typedef struct {
    const uint8_t *p;
    size_t n, off;
    int bad;
} rd;

static uint8_t rd_u8(rd *r)
{
    if (r->off + 1 > r->n) {
        r->bad = 1;
        return 0;
    }
    return r->p[r->off++];
}

static uint16_t rd_u16(rd *r)
{
    uint16_t lo = rd_u8(r);
    return (uint16_t)(lo | rd_u8(r) << 8);
}

/* len u8 + bytes, at most max, into out[max + 1]. */
static void rd_str(rd *r, size_t max, char *out)
{
    size_t len = rd_u8(r);
    if (r->bad || len > max || r->off + len > r->n) {
        r->bad = 1;
        out[0] = 0;
        return;
    }
    memcpy(out, r->p + r->off, len);
    out[len] = 0;
    r->off += len;
}

static int rd_end(const rd *r) { return r->bad || r->off != r->n ? -1 : 0; }

static void rd_agent(rd *r, deck_agent *a)
{
    a->id = rd_u8(r);
    a->state = rd_u8(r);
    rd_str(r, DECK_MAX_AGENT_NAME, a->name);
    rd_str(r, DECK_MAX_AGENT_SUMMARY, a->sum);
    if (a->state > 4) r->bad = 1;
}

int deck_parse_agent_list(const uint8_t *p, size_t n, deck_agent *out, int max, int *count)
{
    rd r = {p, n, 0, 0};
    int k = rd_u8(&r);
    if (k > DECK_MAX_AGENTS || k > max) return -1;
    for (int i = 0; i < k && !r.bad; i++) rd_agent(&r, &out[i]);
    if (rd_end(&r) != 0) return -1;
    *count = k;
    return 0;
}

int deck_parse_macros(const uint8_t *p, size_t n, deck_macro out[DECK_MAX_MACROS], int *count)
{
    rd r = {p, n, 0, 0};
    int k = rd_u8(&r);
    if (k > DECK_MAX_MACROS) return -1;
    for (int i = 0; i < k && !r.bad; i++) {
        rd_str(&r, DECK_MAX_MACRO_LABEL, out[i].label);
        rd_str(&r, DECK_MAX_MACRO_TEXT, out[i].text);
    }
    if (rd_end(&r) != 0) return -1;
    *count = k;
    return 0;
}

int deck_parse_agent_update(const uint8_t *p, size_t n, deck_agent *out)
{
    rd r = {p, n, 0, 0};
    rd_agent(&r, out);
    return rd_end(&r);
}

int deck_parse_approval_req(const uint8_t *p, size_t n, deck_approval *out)
{
    rd r = {p, n, 0, 0};
    out->id = rd_u16(&r);
    out->agent = rd_u8(&r);
    out->prod = rd_u8(&r) != 0;
    rd_str(&r, DECK_MAX_APPROVAL_TITLE, out->title);
    out->n_kv = rd_u8(&r);
    if (out->n_kv > DECK_MAX_APPROVAL_KV) return -1;
    for (int i = 0; i < out->n_kv && !r.bad; i++) {
        rd_str(&r, DECK_MAX_KV_KEY, out->key[i]);
        rd_str(&r, DECK_MAX_KV_VALUE, out->val[i]);
    }
    return rd_end(&r);
}

int deck_parse_approval_done(const uint8_t *p, size_t n, uint16_t *id, uint8_t *outcome)
{
    rd r = {p, n, 0, 0};
    *id = rd_u16(&r);
    *outcome = rd_u8(&r);
    if (*outcome > 4) return -1;
    return rd_end(&r);
}

int deck_parse_notify(const uint8_t *p, size_t n, uint8_t *level, char text[DECK_MAX_NOTIFY + 1])
{
    rd r = {p, n, 0, 0};
    *level = rd_u8(&r);
    rd_str(&r, DECK_MAX_NOTIFY, text);
    return rd_end(&r);
}

void deck_put_approval_resp(deck_link *l, uint8_t chan, uint16_t id, uint8_t decision, const char *note, size_t n)
{
    uint8_t b[4 + DECK_MAX_NOTE];
    if (n > DECK_MAX_NOTE) {
        l->tx_overflow = 1;
        return;
    }
    put_le16(b, id);
    b[2] = decision;
    b[3] = (uint8_t)n;
    if (n) memcpy(b + 4, note, n);
    deck_put(l, DECK_APPROVAL_RESP, chan, b, 4 + n);
}

void deck_put_agent_cmd(deck_link *l, uint8_t chan, uint8_t agent, const char *cmd, size_t n)
{
    uint8_t b[2 + DECK_MAX_INPUT_LINE];
    if (n > DECK_MAX_INPUT_LINE) {
        l->tx_overflow = 1;
        return;
    }
    b[0] = agent;
    b[1] = (uint8_t)n;
    if (n) memcpy(b + 2, cmd, n);
    deck_put(l, DECK_AGENT_CMD, chan, b, 2 + n);
}

void deck_put_detail_req(deck_link *l, uint8_t chan, uint8_t what, uint16_t id)
{
    uint8_t b[3] = {what, (uint8_t)id, (uint8_t)(id >> 8)};
    deck_put(l, DECK_DETAIL_REQ, chan, b, sizeof b);
}
