#include "selftest.h"

#include <stdio.h>
#include <string.h>

#include "monocypher.h"
#include "plat.h"
#include "proto.h"
#include "rng.h"
#include "screen.h"
#include "vectors.h"

static selftest_log_fn log_fn;
static int failures;
static char label[96];

static void expect(const char *what, int cond)
{
    if (!cond) failures++;
    if (log_fn) log_fn(cond, what);
}

static void expect_eq(const char *what, const uint8_t *got, const uint8_t *want, size_t n)
{
    expect(what, memcmp(got, want, n) == 0);
}

/* Big buffers live in static storage: the PSP main thread stack is small. */
static deck_link tl;
static deck_screen ts;
static uint8_t buf[2 + 4096 + 16];

/* ---- Monocypher primitives, exactly as the handshake uses them ---- */

static void test_primitives(void)
{
    uint8_t pub[32], dh[32], okm[64], confirm[16];

    crypto_x25519_public_key(pub, HS_EC_PRIV);
    expect_eq("x25519 client public key", pub, HS_EC_PUB, 32);
    crypto_x25519_public_key(pub, HS_ES_PRIV);
    expect_eq("x25519 server public key", pub, HS_ES_PUB, 32);
    crypto_x25519(dh, HS_EC_PRIV, HS_ES_PUB);
    expect_eq("x25519 shared secret (client side)", dh, HS_DH, 32);
    crypto_x25519(dh, HS_ES_PRIV, HS_EC_PUB);
    expect_eq("x25519 shared secret (server side)", dh, HS_DH, 32);

    crypto_blake2b_ctx ctx;
    crypto_blake2b_keyed_init(&ctx, 64, HS_PSK, 32);
    crypto_blake2b_update(&ctx, HS_DH, 32);
    crypto_blake2b_update(&ctx, HS_EC_PUB, 32);
    crypto_blake2b_update(&ctx, HS_ES_PUB, 32);
    crypto_blake2b_update(&ctx, HS_NONCE_C, 16);
    crypto_blake2b_update(&ctx, HS_NONCE_S, 16);
    crypto_blake2b_final(&ctx, okm);
    expect_eq("kdf k_c2s", okm, HS_K_C2S, 32);
    expect_eq("kdf k_s2c", okm + 32, HS_K_S2C, 32);
    crypto_blake2b_keyed(confirm, 16, okm + 32, 32, (const uint8_t *)"srv-confirm", 11);
    expect_eq("confirm_s", confirm, HS_CONFIRM_S, 16);
    crypto_blake2b_keyed(confirm, 16, okm, 32, (const uint8_t *)"cli-confirm", 11);
    expect_eq("confirm_c", confirm, HS_CONFIRM_C, 16);
}

/* ---- handshake through proto.c ---- */

static void test_handshake(void)
{
    deck_hs hs;
    uint8_t seed[DECK_SEED_SIZE], hello[DECK_HELLO_SIZE], welcome[DECK_WELCOME_SIZE];
    uint8_t confirm[16], kc[32], ks[32], psk[32];

    memcpy(seed, HS_EC_PRIV, 32);
    memcpy(seed + 32, HS_NONCE_C, 16);
    deck_hs_hello(&hs, seed, hello);
    expect_eq("HELLO bytes", hello, HS_HELLO, sizeof hello);
    int rc = deck_hs_finish(&hs, HS_PSK, HS_WELCOME, confirm, kc, ks);
    expect("WELCOME accepted with the right PSK", rc == 0);
    expect_eq("CONFIRM bytes", confirm, HS_CONFIRM, 16);
    expect_eq("session key c2s", kc, HS_K_C2S, 32);
    expect_eq("session key s2c", ks, HS_K_S2C, 32);
    uint8_t zero[32] = {0};
    expect("ephemeral private key wiped", memcmp(hs.priv, zero, 32) == 0);

    memcpy(psk, HS_PSK, 32);
    psk[31] ^= 1;
    deck_hs_hello(&hs, seed, hello);
    expect("WELCOME rejected with a wrong PSK", deck_hs_finish(&hs, psk, HS_WELCOME, confirm, kc, ks) != 0);

    memcpy(welcome, HS_WELCOME, sizeof welcome);
    welcome[63] ^= 0x80;
    deck_hs_hello(&hs, seed, hello);
    expect("WELCOME rejected with a corrupt confirm_s", deck_hs_finish(&hs, HS_PSK, welcome, confirm, kc, ks) != 0);

    /* e_s = 0 (a low-order point) gives an all-zero DH: must be refused even
     * though the attacker could compute a matching confirm_s for it. */
    memset(welcome, 0, 32);
    deck_hs_hello(&hs, seed, hello);
    expect("all-zero DH result rejected", deck_hs_finish(&hs, HS_PSK, welcome, confirm, kc, ks) != 0);
}

/* ---- AEAD frames ---- */

static void test_frames(void)
{
    static uint8_t plain[1024];
    for (size_t i = 0; i < sizeof FRAME_VECS / sizeof FRAME_VECS[0]; i++) {
        const struct frame_vec *v = &FRAME_VECS[i];
        size_t n = v->plain_len;

        deck_seal(v->key, v->counter, v->plain, n, buf);
        snprintf(label, sizeof label, "seal: %s", v->name);
        expect(label, v->frame_len == n + 18 && memcmp(buf, v->frame, v->frame_len) == 0);

        memcpy(buf + 2, v->plain, n); /* in place, as deck_flush does */
        deck_seal(v->key, v->counter, buf + 2, n, buf);
        snprintf(label, sizeof label, "seal in place: %s", v->name);
        expect(label, memcmp(buf, v->frame, v->frame_len) == 0);

        int rc = deck_open(v->key, v->counter, v->frame + 2, n + 16, plain);
        snprintf(label, sizeof label, "open: %s", v->name);
        expect(label, rc == 0 && memcmp(plain, v->plain, n) == 0);

        rc = deck_open(v->key, v->counter + 1, v->frame + 2, n + 16, plain);
        snprintf(label, sizeof label, "wrong counter rejected: %s", v->name);
        expect(label, rc != 0);

        memcpy(buf, v->frame, v->frame_len);
        buf[2 + (n ? n - 1 : 0)] ^= 1; /* flip a ciphertext (or tag) bit */
        snprintf(label, sizeof label, "tampered frame rejected: %s", v->name);
        expect(label, deck_open(v->key, v->counter, buf + 2, n + 16, plain) != 0);
    }

    deck_seal(HS_K_C2S, 0, HS_FIRST_C2S_PLAIN, sizeof HS_FIRST_C2S_PLAIN, buf);
    expect_eq("first client frame (PING) after handshake", buf, HS_FIRST_C2S_FRAME, sizeof HS_FIRST_C2S_FRAME);
    int rc = deck_open(HS_K_S2C, 0, HS_FIRST_S2C_FRAME + 2, sizeof HS_FIRST_S2C_FRAME - 2, plain);
    expect("first hub frame (PONG) decrypts",
           rc == 0 && memcmp(plain, HS_FIRST_S2C_PLAIN, sizeof HS_FIRST_S2C_PLAIN) == 0);
}

/* ---- message packing ---- */

static int encode_vec(const struct msg_vec *v)
{
    const uint8_t *p = v->payload;
    switch (v->type) {
    case DECK_PING: deck_put_ping(&tl, v->chan, deck_le32(p)); break;
    case DECK_PONG: deck_put_pong(&tl, v->chan, deck_le32(p)); break;
    case DECK_ACK: deck_put_ack(&tl, v->chan, deck_le16(p)); break;
    case DECK_RESUME:
        if (v->chan != 0) return 0; /* the C encoder always uses channel 0 */
        deck_put_resume(&tl, p);
        break;
    case DECK_OPEN: deck_put_open(&tl, v->chan, p[0]); break;
    case DECK_CLOSE: deck_put_close(&tl, v->chan); break;
    case DECK_INPUT_LINE: deck_put_input_line(&tl, v->chan, (const char *)p + 1, p[0]); break;
    case DECK_INPUT_KEY: deck_put_input_key(&tl, v->chan, p[0], p[1]); break;
    case DECK_BENCH_REQ: deck_put_bench_req(&tl, v->chan, deck_le32(p), deck_le16(p + 4)); break;
    case DECK_APPROVAL_RESP: deck_put_approval_resp(&tl, v->chan, deck_le16(p), p[2], (const char *)p + 4, p[3]); break;
    case DECK_AGENT_CMD: deck_put_agent_cmd(&tl, v->chan, p[0], (const char *)p + 2, p[1]); break;
    case DECK_DETAIL_REQ: deck_put_detail_req(&tl, v->chan, p[0], deck_le16(p + 1)); break;
    default: return 0;
    }
    return 1;
}

static const struct msg_vec *find_vec(const char *name)
{
    for (size_t i = 0; i < sizeof MSG_VECS / sizeof MSG_VECS[0]; i++)
        if (strcmp(MSG_VECS[i].name, name) == 0) return &MSG_VECS[i];
    return NULL;
}

/* The decoders against the Go encoder's bytes, and their limits. */
static void test_agent_decoders(void)
{
    static deck_agent ag[DECK_MAX_AGENTS];
    static deck_approval ap;
    int n = 0;
    const struct msg_vec *v = find_vec("AGENT_LIST");
    expect("decode AGENT_LIST", v && deck_parse_agent_list(v->payload, v->payload_len, ag, DECK_MAX_AGENTS, &n) == 0 &&
                                    n == 2 && ag[0].id == 1 && strcmp(ag[0].name, "qm") == 0 &&
                                    strcmp(ag[0].sum, "ok") == 0 && ag[1].state == 2 && ag[1].sum[0] == 0);
    expect("AGENT_LIST over the caller's capacity rejected",
           v && deck_parse_agent_list(v->payload, v->payload_len, ag, 1, &n) != 0);
    v = find_vec("AGENT_UPDATE");
    expect("decode AGENT_UPDATE", v && deck_parse_agent_update(v->payload, v->payload_len, &ag[0]) == 0 &&
                                      ag[0].id == 3 && ag[0].state == 3 && strcmp(ag[0].sum, "down") == 0);
    expect("AGENT_UPDATE with a trailing byte rejected",
           v && deck_parse_agent_update(v->payload, v->payload_len + 1, &ag[0]) != 0);
    v = find_vec("APPROVAL_REQ");
    expect("decode APPROVAL_REQ", v && deck_parse_approval_req(v->payload, v->payload_len, &ap) == 0 &&
                                      ap.id == 0x0102 && ap.agent == 1 && ap.prod && strcmp(ap.title, "Go?") == 0 &&
                                      ap.n_kv == 1 && strcmp(ap.key[0], "WHY") == 0 && strcmp(ap.val[0], "x") == 0);
    uint16_t id = 0;
    uint8_t outcome = 0, level = 0;
    char text[DECK_MAX_NOTIFY + 1];
    v = find_vec("APPROVAL_DONE");
    expect("decode APPROVAL_DONE", v && deck_parse_approval_done(v->payload, v->payload_len, &id, &outcome) == 0 &&
                                       id == 0x0102 && outcome == 3);
    v = find_vec("NOTIFY");
    expect("decode NOTIFY", v && deck_parse_notify(v->payload, v->payload_len, &level, text) == 0 && level == 1 &&
                                strcmp(text, "hi") == 0);

    static deck_macro mac[DECK_MAX_MACROS];
    v = find_vec("MACROS");
    expect("decode MACROS", v && deck_parse_macros(v->payload, v->payload_len, mac, &n) == 0 && n == 2 &&
                                strcmp(mac[0].label, "df") == 0 && strcmp(mac[0].text, "df -h") == 0 &&
                                strcmp(mac[1].label, "up") == 0 && mac[1].text[0] == 0);
    static const uint8_t many_macros[] = {13};
    expect("MACROS with 13 entries rejected", deck_parse_macros(many_macros, sizeof many_macros, mac, &n) != 0);
    static const uint8_t long_label[] = {1, 17};
    expect("MACROS label over 16 rejected", deck_parse_macros(long_label, sizeof long_label, mac, &n) != 0);

    static uint8_t big[2 + 61];
    big[0] = 0, big[1] = 61;
    expect("NOTIFY over 60 bytes rejected", deck_parse_notify(big, sizeof big, &level, text) != 0);
    static const uint8_t bad_title[] = {1, 0, 1, 0, 49};
    expect("APPROVAL_REQ title over 48 rejected", deck_parse_approval_req(bad_title, sizeof bad_title, &ap) != 0);
    static const uint8_t five_kv[] = {1, 0, 1, 0, 0, 5};
    expect("APPROVAL_REQ with 5 KV lines rejected", deck_parse_approval_req(five_kv, sizeof five_kv, &ap) != 0);
    static const uint8_t bad_state[] = {1, 9, 0, 0};
    expect("agent state out of range rejected", deck_parse_agent_update(bad_state, sizeof bad_state, &ag[0]) != 0);
}

static void test_messages(void)
{
    for (size_t i = 0; i < sizeof MSG_VECS / sizeof MSG_VECS[0]; i++) {
        const struct msg_vec *v = &MSG_VECS[i];
        deck_msg m;
        size_t off = 0;
        int rc = deck_next_msg(v->packed, v->packed_len, &off, &m);
        snprintf(label, sizeof label, "parse %s", v->name);
        expect(label, rc == 1 && m.type == v->type && m.chan == v->chan && m.len == v->payload_len &&
                          memcmp(m.payload, v->payload, v->payload_len) == 0 &&
                          deck_next_msg(v->packed, v->packed_len, &off, &m) == 0);
        if (v->packed_len > 4) {
            off = 0;
            snprintf(label, sizeof label, "truncated %s rejected", v->name);
            expect(label, deck_next_msg(v->packed, v->packed_len - 1, &off, &m) == -1);
        }

        deck_link_init_plain(&tl, -1);
        if (encode_vec(v)) {
            snprintf(label, sizeof label, "encode %s", v->name);
            expect(label, !tl.tx_overflow && tl.tx_len == v->packed_len &&
                              memcmp(tl.tx + 2, v->packed, v->packed_len) == 0);
        }
    }
    test_agent_decoders();
    deck_link_init_plain(&tl, -1);
    deck_put_input_line(&tl, 0, "x", DECK_MAX_INPUT_LINE + 1);
    expect("INPUT_LINE over 240 bytes refused", tl.tx_overflow);
}

/* ---- screen diffs ---- */

static void load_grid(deck_screen *s, int cols, int rows, const uint8_t *cells)
{
    screen_init(s, (uint8_t)cols, (uint8_t)rows, 0);
    for (int r = 0; r < rows; r++)
        for (int c = 0; c < cols; c++) {
            s->cells[r * DECK_GRID_COLS + c].ch = cells[2 * (r * cols + c)];
            s->cells[r * DECK_GRID_COLS + c].attr = cells[2 * (r * cols + c) + 1];
        }
}

static int grid_equals(const deck_screen *s, int cols, int rows, const uint8_t *cells)
{
    for (int r = 0; r < rows; r++)
        for (int c = 0; c < cols; c++) {
            const deck_cell *x = &s->cells[r * DECK_GRID_COLS + c];
            if (x->ch != cells[2 * (r * cols + c)] || x->attr != cells[2 * (r * cols + c) + 1]) return 0;
        }
    return 1;
}

static void test_screen(void)
{
    static uint8_t msg[4 + 2 * DECK_GRID_COLS * DECK_GRID_ROWS];
    for (size_t i = 0; i < sizeof DIFF_VECS / sizeof DIFF_VECS[0]; i++) {
        const struct diff_vec *v = &DIFF_VECS[i];
        load_grid(&ts, v->cols, v->rows, v->base);
        int rc = screen_apply_runs(&ts, v->runs, v->runs_len);
        snprintf(label, sizeof label, "diff: %s", v->name);
        expect(label, rc == SCREEN_OK && grid_equals(&ts, v->cols, v->rows, v->result));

        /* Same runs inside a SCREEN_DIFF message, against a held seq. */
        load_grid(&ts, v->cols, v->rows, v->base);
        ts.seq = 41, ts.have_seq = 1;
        msg[0] = 42, msg[1] = 0, msg[2] = 41, msg[3] = 0;
        memcpy(msg + 4, v->runs, v->runs_len);
        rc = screen_apply_diff(&ts, msg, 4 + v->runs_len);
        snprintf(label, sizeof label, "SCREEN_DIFF: %s", v->name);
        expect(label, rc == SCREEN_OK && ts.seq == 42 && grid_equals(&ts, v->cols, v->rows, v->result));

        load_grid(&ts, v->cols, v->rows, v->base);
        ts.seq = 40, ts.have_seq = 1;
        rc = screen_apply_diff(&ts, msg, 4 + v->runs_len);
        snprintf(label, sizeof label, "diff on the wrong base dropped: %s", v->name);
        expect(label, rc == SCREEN_RESYNC && ts.seq == 40 && grid_equals(&ts, v->cols, v->rows, v->base));

        /* SCREEN_FULL carrying the result grid. */
        screen_init(&ts, 1, 1, 0);
        msg[0] = 9, msg[1] = 0, msg[2] = (uint8_t)v->cols, msg[3] = (uint8_t)v->rows;
        memcpy(msg + 4, v->result, (size_t)v->cols * v->rows * 2);
        rc = screen_apply_full(&ts, msg, 4 + (size_t)v->cols * v->rows * 2);
        snprintf(label, sizeof label, "SCREEN_FULL: %s", v->name);
        expect(label, rc == SCREEN_OK && ts.have_seq && ts.seq == 9 && ts.cols == v->cols &&
                          grid_equals(&ts, v->cols, v->rows, v->result));
    }

    /* Bad diffs leave the screen untouched. Grid 12x4 from the vectors. */
    const struct diff_vec *v = &DIFF_VECS[1];
    static const struct {
        const char *name;
        uint8_t runs[8];
        size_t len;
    } bad[] = {
        {"row out of range", {4, 0, 1, 'x', 1, 0xFF}, 6},
        {"run crosses the row end", {0, 11, 2, 'x', 1, 'y', 1, 0xFF}, 8},
        {"RLE crosses the row end", {0, 10, 0x83, 'x', 1, 0xFF}, 6},
        {"zero-length run", {0, 0, 0, 0xFF}, 4},
        {"missing terminator", {0, 0, 1, 'x', 1}, 5},
        {"bytes after terminator", {0xFF, 0}, 2},
        {"truncated cells", {0, 0, 2, 'x', 1, 0xFF}, 6},
    };
    for (size_t i = 0; i < sizeof bad / sizeof bad[0]; i++) {
        /* A valid first run, then the bad one: nothing may be applied. */
        uint8_t runs[16] = {1, 0, 1, '!', 2};
        memcpy(runs + 5, bad[i].runs, bad[i].len);
        load_grid(&ts, v->cols, v->rows, v->base);
        int rc = screen_apply_runs(&ts, runs, 5 + bad[i].len);
        snprintf(label, sizeof label, "bad diff rejected, screen untouched: %s", bad[i].name);
        expect(label, rc == SCREEN_BAD && grid_equals(&ts, v->cols, v->rows, v->base));
    }

    screen_init(&ts, 1, 1, 0);
    msg[0] = 1, msg[1] = 0, msg[2] = DECK_GRID_COLS + 1, msg[3] = 1;
    expect("SCREEN_FULL wider than 60 rejected", screen_apply_full(&ts, msg, 4 + 2 * (DECK_GRID_COLS + 1)) == SCREEN_BAD);
    msg[2] = 2, msg[3] = 1;
    expect("SCREEN_FULL with missing cells rejected", screen_apply_full(&ts, msg, 4 + 3) == SCREEN_BAD);
    expect("SCREEN_FULL with extra cells rejected", screen_apply_full(&ts, msg, 4 + 5) == SCREEN_BAD);

    static const uint8_t cur[3] = {5, 2, 1};
    expect("CURSOR applied", screen_apply_cursor(&ts, cur, 3) == SCREEN_OK && ts.cur_col == 5 && ts.cur_row == 2 &&
                                 ts.cur_visible);
}

static void test_rng(void)
{
    uint8_t a[48], b[48];
    rng_mix_u64(plat_now_us());
    rng_bytes(a, sizeof a);
    rng_bytes(b, sizeof b);
    expect("rng: consecutive draws differ", memcmp(a, b, sizeof a) != 0);
    int all_same = 1;
    for (size_t i = 1; i < sizeof a; i++) all_same &= a[i] == a[0];
    expect("rng: output is not constant", !all_same);
}

int selftest_run(selftest_log_fn log)
{
    log_fn = log;
    failures = 0;
    test_primitives();
    test_handshake();
    test_frames();
    test_messages();
    test_screen();
    test_rng();
    return failures;
}

void selftest_speed(char *out, size_t cap)
{
    deck_hs hs;
    uint8_t seed[DECK_SEED_SIZE] = {1}, hello[DECK_HELLO_SIZE], confirm[16], kc[32], ks[32];
    uint64_t t0 = plat_now_us();
    deck_hs_hello(&hs, seed, hello);
    uint64_t t1 = plat_now_us();
    deck_hs_finish(&hs, HS_PSK, HS_WELCOME, confirm, kc, ks); /* fails the confirm; same cost */
    uint64_t t2 = plat_now_us();

    /* AEAD over full-screen-sized frames (60x34 SCREEN_FULL = 4,088 bytes). */
    const int reps = 32;
    const size_t n = 4096;
    memset(buf, 0x5a, sizeof buf);
    uint64_t t3 = plat_now_us();
    for (int i = 0; i < reps; i++) deck_seal(HS_K_C2S, (uint64_t)i, buf + 2, n, buf);
    uint64_t t4 = plat_now_us();
    uint64_t us = t4 - t3 ? t4 - t3 : 1;
    unsigned kbs = (unsigned)((uint64_t)reps * n * 1000000u / us / 1024u);
    snprintf(out, cap,
             "x25519 keygen %u.%u ms, handshake math %u.%u ms\n"
             "AEAD seal 4 KB frames: %u KB/s (%u.%u ms per frame)\n",
             (unsigned)((t1 - t0) / 1000), (unsigned)((t1 - t0) % 1000 / 100), (unsigned)((t2 - t1) / 1000),
             (unsigned)((t2 - t1) % 1000 / 100), kbs, (unsigned)(us / reps / 1000),
             (unsigned)(us / reps % 1000 / 100));
}
