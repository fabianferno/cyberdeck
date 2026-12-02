/* psp-deck wire protocol, C side. Must stay byte-for-byte compatible with
 * hub/proto (Go); see docs/PROTOCOL.md. Portable C99: no PSP headers here, so
 * the same code is tested on the host (psp/tests/, `make test`).
 *
 * A link is either ENCRYPTED (deck_handshake: X25519 + BLAKE2b + XChaCha20-
 * Poly1305 via Monocypher, the only mode the real hub speaks) or PLAINTEXT
 * (deck_link_init_plain: len u16 | messages, only for the M3 LAN bench
 * against tools/benchhub). */
#ifndef DECK_PROTO_H
#define DECK_PROTO_H

#include <stddef.h>
#include <stdint.h>

enum {
    DECK_PING = 0x01,
    DECK_PONG = 0x02,
    DECK_ACK = 0x03,
    DECK_RESUME = 0x04,
    DECK_SESSION = 0x05,
    DECK_OPEN = 0x10,
    DECK_CLOSE = 0x11,
    DECK_SCREEN_FULL = 0x20,
    DECK_SCREEN_DIFF = 0x21,
    DECK_CURSOR = 0x22,
    DECK_INPUT_LINE = 0x30,
    DECK_INPUT_KEY = 0x31,
    DECK_MACROS = 0x32,
    DECK_AGENT_LIST = 0x40,
    DECK_AGENT_UPDATE = 0x41,
    DECK_APPROVAL_REQ = 0x42,
    DECK_APPROVAL_RESP = 0x43,
    DECK_AGENT_CMD = 0x44,
    DECK_DETAIL_REQ = 0x45,
    DECK_APPROVAL_DONE = 0x46,
    DECK_NOTIFY = 0x50,
    DECK_BENCH_REQ = 0x60,
    DECK_BENCH_DATA = 0x61,
    DECK_BENCH_DONE = 0x62,
};

enum { DECK_KIND_TERM = 1, DECK_KIND_AGENTS, DECK_KIND_CHAT, DECK_KIND_LOGS, DECK_KIND_BENCH };

#define DECK_PSK_SIZE 32
#define DECK_TAG_SIZE 16
#define DECK_HELLO_SIZE 51   /* "DK" | ver | e_c[32] | nonce_c[16] */
#define DECK_WELCOME_SIZE 64 /* e_s[32] | nonce_s[16] | confirm_s[16] */
#define DECK_CONFIRM_SIZE 16
#define DECK_SEED_SIZE 48    /* ephemeral private key[32] | nonce_c[16] */
#define DECK_MAX_INPUT_LINE 240
#define DECK_MAX_NOTIFY 60
#define DECK_MAX_AGENTS 32
#define DECK_MAX_AGENT_NAME 14
#define DECK_MAX_AGENT_SUMMARY 40
#define DECK_MAX_APPROVAL_TITLE 48
#define DECK_MAX_APPROVAL_KV 4
#define DECK_MAX_KV_KEY 12
#define DECK_MAX_KV_VALUE 44
#define DECK_MAX_NOTE 240
#define DECK_MAX_MACROS 12
#define DECK_MAX_MACRO_LABEL 16
#define DECK_MAX_MACRO_TEXT 120

enum { DECK_DENY = 0, DECK_APPROVE = 1, DECK_SNOOZE = 2 };
enum { DECK_DETAIL_AGENT = 1, DECK_DETAIL_APPROVAL = 2 };
#define DECK_HANDSHAKE_TIMEOUT_MS 5000 /* the hub drops unauthenticated peers after 3 s */
#define DECK_IDLE_TIMEOUT_MS 15000     /* PROTOCOL.md §5: dead after 15 s without traffic */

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
    int secure; /* 1 after deck_handshake, 0 for the plaintext bench link */
    int dead;   /* set after any I/O, auth or counter failure; the link is unusable */
    int timeout_ms; /* a receive that waits longer than this fails (0 = wait forever) */
    uint8_t k_tx[32], k_rx[32];
    uint64_t ctr_tx, ctr_rx;
    size_t tx_len; /* bytes of packed messages queued in tx */
    int tx_overflow;
    uint8_t tx[2 + DECK_TX_MAX + DECK_TAG_SIZE];
    uint8_t rx[DECK_PLAIN_MAX + DECK_TAG_SIZE];
} deck_link;

/* ---- handshake (pure functions, no I/O; tested against test-vectors/) ---- */

typedef struct {
    uint8_t priv[32];
    uint8_t pub[32];
    uint8_t nonce[16];
} deck_hs;

/* Builds HELLO from 48 random bytes (private key, then nonce: the same order
 * as the Go client reads them). */
void deck_hs_hello(deck_hs *hs, const uint8_t seed[DECK_SEED_SIZE], uint8_t hello[DECK_HELLO_SIZE]);

/* Checks WELCOME and derives the session keys. On success returns 0 and fills
 * confirm_c (to send) and the keys. Returns -1 for an all-zero DH result or a
 * confirm_s mismatch (wrong PSK). Wipes hs->priv either way. */
int deck_hs_finish(deck_hs *hs, const uint8_t psk[DECK_PSK_SIZE], const uint8_t welcome[DECK_WELCOME_SIZE],
                   uint8_t confirm_c[DECK_CONFIRM_SIZE], uint8_t k_c2s[32], uint8_t k_s2c[32]);

/* ---- framing (pure) ---- */

/* frame = len u16 | ciphertext | tag. Writes 2 + n + 16 bytes to out; out may
 * start 2 bytes before plain (in-place). */
void deck_seal(const uint8_t key[32], uint64_t counter, const uint8_t *plain, size_t n, uint8_t *out);

/* Decrypts body (ciphertext | tag, body_len >= 16) into plain (may equal
 * body). Returns 0, or -1 if authentication fails. */
int deck_open(const uint8_t key[32], uint64_t counter, const uint8_t *body, size_t body_len, uint8_t *plain);

/* ---- links ---- */

/* Plaintext link (M3 LAN bench against tools/benchhub only). */
void deck_link_init_plain(deck_link *l, int fd);

/* Runs the client handshake on a connected socket. seed: 48 fresh random
 * bytes. 0 on success (link is encrypted); -1 on any failure, deliberately
 * without saying which (wrong key and bad server look the same). */
int deck_handshake(deck_link *l, int fd, const uint8_t psk[DECK_PSK_SIZE], const uint8_t seed[DECK_SEED_SIZE]);

/* Erases keys and buffers (call after closing the socket). */
void deck_link_wipe(deck_link *l);

/* Queue one message (type | chan | plen u16 | payload) for the next frame. */
void deck_put(deck_link *l, uint8_t type, uint8_t chan, const uint8_t *payload, size_t n);
void deck_put_ping(deck_link *l, uint8_t chan, uint32_t t);
void deck_put_pong(deck_link *l, uint8_t chan, uint32_t t);
void deck_put_ack(deck_link *l, uint8_t chan, uint16_t seq);
void deck_put_resume(deck_link *l, const uint8_t session_id[16]);
void deck_put_open(deck_link *l, uint8_t chan, uint8_t kind);
void deck_put_close(deck_link *l, uint8_t chan);
void deck_put_input_line(deck_link *l, uint8_t chan, const char *text, size_t n);
void deck_put_input_key(deck_link *l, uint8_t chan, uint8_t key, uint8_t mods);
void deck_put_bench_req(deck_link *l, uint8_t chan, uint32_t bytes, uint16_t chunk);

/* Send everything queued as one frame. 0 on success, -1 on error. */
int deck_flush(deck_link *l);

/* Read one frame and leave its plaintext in l->rx. 0 on success, -1 on I/O
 * error, oversize frame or failed authentication (the link is then dead). */
int deck_recv_frame(deck_link *l, size_t *plain_len);

/* Waits up to timeout_ms for incoming data: 1 = readable, 0 = nothing yet,
 * -1 = error. Lets a UI loop poll the link without blocking. */
int deck_poll(deck_link *l, int timeout_ms);

/* Iterate the messages of a frame: 1 = message returned, 0 = end, -1 = malformed. */
int deck_next_msg(const uint8_t *plain, size_t plain_len, size_t *off, deck_msg *m);

/* ---- agent messages (decoders validate every length limit; strings are
 * copied NUL-terminated, in font-atlas encoding) ---- */

typedef struct {
    uint8_t id, state;
    char name[DECK_MAX_AGENT_NAME + 1];
    char sum[DECK_MAX_AGENT_SUMMARY + 1];
} deck_agent;

typedef struct {
    uint16_t id;
    uint8_t agent, prod, n_kv;
    char title[DECK_MAX_APPROVAL_TITLE + 1];
    char key[DECK_MAX_APPROVAL_KV][DECK_MAX_KV_KEY + 1];
    char val[DECK_MAX_APPROVAL_KV][DECK_MAX_KV_VALUE + 1];
} deck_approval;

/* All return 0, or -1 for a malformed payload. */
int deck_parse_agent_list(const uint8_t *p, size_t n, deck_agent *out, int max, int *count);
int deck_parse_agent_update(const uint8_t *p, size_t n, deck_agent *out);
int deck_parse_approval_req(const uint8_t *p, size_t n, deck_approval *out);
int deck_parse_approval_done(const uint8_t *p, size_t n, uint16_t *id, uint8_t *outcome);
/* TERM macros menu (MACROS): label and the line it puts into the editor. */
typedef struct {
    char label[DECK_MAX_MACRO_LABEL + 1];
    char text[DECK_MAX_MACRO_TEXT + 1];
} deck_macro;

int deck_parse_macros(const uint8_t *p, size_t n, deck_macro out[DECK_MAX_MACROS], int *count);
int deck_parse_notify(const uint8_t *p, size_t n, uint8_t *level, char text[DECK_MAX_NOTIFY + 1]);

void deck_put_approval_resp(deck_link *l, uint8_t chan, uint16_t id, uint8_t decision, const char *note, size_t n);
void deck_put_agent_cmd(deck_link *l, uint8_t chan, uint8_t agent, const char *cmd, size_t n);
void deck_put_detail_req(deck_link *l, uint8_t chan, uint8_t what, uint16_t id);

uint16_t deck_le16(const uint8_t *p);
uint32_t deck_le32(const uint8_t *p);

#endif
