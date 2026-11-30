/* Entropy pool for the handshake's ephemeral key and nonce.
 *
 * The PSP has no CSPRNG reachable from user mode, so the client mixes every
 * source it has (timer jitter, RTC, MAC address, Wi-Fi join timing, network
 * arrival times, a seed file saved on the memory stick) into a BLAKE2b pool
 * and draws output from it. Each draw ratchets the pool forward so earlier
 * outputs cannot be recomputed from a later state.
 *
 * Even if this pool were weak, sessions would still get fresh keys: the hub
 * contributes its own random ephemeral key and nonce. What the pool protects
 * is forward secrecy of recorded traffic. Portable C99; tested on the host. */
#ifndef DECK_RNG_H
#define DECK_RNG_H

#include <stddef.h>
#include <stdint.h>

/* Mix bytes into the pool. Safe to call often with cheap, low-entropy data
 * (timestamps); never removes entropy. */
void rng_mix(const void *data, size_t n);

/* Mix a 64-bit value (typically a microsecond timestamp). */
void rng_mix_u64(uint64_t v);

/* Fill out with pool output and ratchet the pool. */
void rng_bytes(uint8_t *out, size_t n);

/* Number of rng_mix calls so far (for a "pool is warm" sanity check). */
uint32_t rng_mix_count(void);

#endif
