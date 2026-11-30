/* Functions each platform (PSP, host tests) provides to the portable code. */
#ifndef DECK_PLAT_H
#define DECK_PLAT_H

#include <stdint.h>

/* Monotonic microseconds. */
uint64_t plat_now_us(void);

#endif
