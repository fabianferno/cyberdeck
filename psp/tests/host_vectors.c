/* Host-side proof that Monocypher produces the same bytes as the Go hub.
 *
 * Checks every crypto vector in test-vectors/vectors.h (generated from the Go
 * implementation) using only the calls the PSP client will make. Build and
 * run with `make test` from the repo root. M4 runs the same checks on device.
 */
#include <stdio.h>
#include <string.h>

#include "monocypher.h"
#include "vectors.h"

static int failures;

static void check(const char *what, const uint8_t *got, const uint8_t *want, size_t n)
{
    if (memcmp(got, want, n) == 0) {
        printf("ok    %s\n", what);
        return;
    }
    failures++;
    printf("FAIL  %s\n      got  ", what);
    for (size_t i = 0; i < n; i++) printf("%02x", got[i]);
    printf("\n      want ");
    for (size_t i = 0; i < n; i++) printf("%02x", want[i]);
    printf("\n");
}

static void expect(const char *what, int cond)
{
    if (!cond) failures++;
    printf("%s  %s\n", cond ? "ok  " : "FAIL", what);
}

/* nonce = counter u64 LE, then 16 zero bytes */
static void frame_nonce(uint8_t nonce[24], uint64_t counter)
{
    memset(nonce, 0, 24);
    for (int i = 0; i < 8; i++) nonce[i] = (uint8_t)(counter >> (8 * i));
}

static void test_handshake(void)
{
    uint8_t pub[32], dh_c[32], dh_s[32], okm[64], confirm[16];

    crypto_x25519_public_key(pub, HS_EC_PRIV);
    check("x25519 client public key", pub, HS_EC_PUB, 32);
    crypto_x25519_public_key(pub, HS_ES_PRIV);
    check("x25519 server public key", pub, HS_ES_PUB, 32);

    crypto_x25519(dh_c, HS_EC_PRIV, HS_ES_PUB);
    crypto_x25519(dh_s, HS_ES_PRIV, HS_EC_PUB);
    check("x25519 shared secret (client side)", dh_c, HS_DH, 32);
    check("x25519 shared secret (server side)", dh_s, HS_DH, 32);

    /* okm = BLAKE2b-512(key=PSK, dh || e_c || e_s || nonce_c || nonce_s) */
    crypto_blake2b_ctx ctx;
    crypto_blake2b_keyed_init(&ctx, 64, HS_PSK, 32);
    crypto_blake2b_update(&ctx, dh_c, 32);
    crypto_blake2b_update(&ctx, HS_EC_PUB, 32);
    crypto_blake2b_update(&ctx, HS_ES_PUB, 32);
    crypto_blake2b_update(&ctx, HS_NONCE_C, 16);
    crypto_blake2b_update(&ctx, HS_NONCE_S, 16);
    crypto_blake2b_final(&ctx, okm);
    check("kdf k_c2s", okm, HS_K_C2S, 32);
    check("kdf k_s2c", okm + 32, HS_K_S2C, 32);

    crypto_blake2b_keyed(confirm, 16, okm + 32, 32, (const uint8_t *)"srv-confirm", 11);
    check("confirm_s", confirm, HS_CONFIRM_S, 16);
    crypto_blake2b_keyed(confirm, 16, okm, 32, (const uint8_t *)"cli-confirm", 11);
    check("confirm_c", confirm, HS_CONFIRM_C, 16);

    /* wire layout: HELLO = "DK" | ver | e_c | nonce_c, WELCOME = e_s | nonce_s | confirm_s */
    expect("HELLO starts with DK, version 0", HS_HELLO[0] == 'D' && HS_HELLO[1] == 'K' && HS_HELLO[2] == 0);
    check("HELLO carries e_c", HS_HELLO + 3, HS_EC_PUB, 32);
    check("HELLO carries nonce_c", HS_HELLO + 35, HS_NONCE_C, 16);
    check("WELCOME carries e_s", HS_WELCOME, HS_ES_PUB, 32);
    check("WELCOME carries nonce_s", HS_WELCOME + 32, HS_NONCE_S, 16);
    check("WELCOME carries confirm_s", HS_WELCOME + 48, HS_CONFIRM_S, 16);
}

static void test_frames(void)
{
    static uint8_t buf[2 + 1024 + 16], plain[1024];
    char label[128];

    for (size_t i = 0; i < sizeof FRAME_VECS / sizeof FRAME_VECS[0]; i++) {
        const struct frame_vec *v = &FRAME_VECS[i];
        uint8_t nonce[24];
        size_t n = v->plain_len;
        frame_nonce(nonce, v->counter);

        /* frame = len u16 LE (ciphertext + tag) | ciphertext | tag */
        buf[0] = (uint8_t)(n + 16);
        buf[1] = (uint8_t)((n + 16) >> 8);
        crypto_aead_lock(buf + 2, buf + 2 + n, v->key, nonce, NULL, 0, v->plain, n);
        snprintf(label, sizeof label, "seal: %s", v->name);
        expect(label, v->frame_len == n + 18 && memcmp(buf, v->frame, v->frame_len) == 0);

        int rc = crypto_aead_unlock(plain, v->frame + 2 + n, v->key, nonce, NULL, 0, v->frame + 2, n);
        snprintf(label, sizeof label, "open: %s", v->name);
        expect(label, rc == 0 && memcmp(plain, v->plain, n) == 0);

        frame_nonce(nonce, v->counter + 1);
        rc = crypto_aead_unlock(plain, v->frame + 2 + n, v->key, nonce, NULL, 0, v->frame + 2, n);
        snprintf(label, sizeof label, "wrong counter rejected: %s", v->name);
        expect(label, rc != 0);
    }
}

int main(void)
{
    test_handshake();
    test_frames();
    if (failures) {
        printf("\n%d check(s) FAILED\n", failures);
        return 1;
    }
    printf("\nall Monocypher checks match the Go vectors\n");
    return 0;
}
