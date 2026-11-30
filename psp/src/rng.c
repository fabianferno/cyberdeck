#include "rng.h"

#include <string.h>

#include "monocypher.h"

static uint8_t pool[64];
static uint32_t mixes;

void rng_mix(const void *data, size_t n)
{
    /* pool = BLAKE2b-512(key=pool, "mix" || data) */
    crypto_blake2b_ctx ctx;
    crypto_blake2b_keyed_init(&ctx, 64, pool, 64);
    crypto_blake2b_update(&ctx, (const uint8_t *)"mix", 3);
    crypto_blake2b_update(&ctx, (const uint8_t *)data, n);
    crypto_blake2b_final(&ctx, pool);
    mixes++;
}

void rng_mix_u64(uint64_t v)
{
    uint8_t b[8];
    for (int i = 0; i < 8; i++) b[i] = (uint8_t)(v >> (8 * i));
    rng_mix(b, sizeof b);
}

void rng_bytes(uint8_t *out, size_t n)
{
    uint8_t block[64];
    uint32_t counter = 0;
    while (n > 0) {
        /* block_i = BLAKE2b-512(key=pool, "out" || i) */
        uint8_t c[4] = {(uint8_t)counter, (uint8_t)(counter >> 8), (uint8_t)(counter >> 16), (uint8_t)(counter >> 24)};
        crypto_blake2b_ctx ctx;
        crypto_blake2b_keyed_init(&ctx, 64, pool, 64);
        crypto_blake2b_update(&ctx, (const uint8_t *)"out", 3);
        crypto_blake2b_update(&ctx, c, 4);
        crypto_blake2b_final(&ctx, block);
        size_t k = n < sizeof block ? n : sizeof block;
        memcpy(out, block, k);
        out += k;
        n -= k;
        counter++;
    }
    /* Ratchet: the new pool is not derivable into the outputs above. */
    crypto_blake2b_keyed(pool, 64, pool, 64, (const uint8_t *)"ratchet", 7);
    crypto_wipe(block, sizeof block);
}

uint32_t rng_mix_count(void) { return mixes; }
