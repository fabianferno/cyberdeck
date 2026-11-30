#ifndef DECK_NET_TCP_H
#define DECK_NET_TCP_H

#include <stdint.h>

/* Opens a TCP connection to a dotted-quad IPv4 address with TCP_NODELAY set,
 * giving up after timeout_ms. Returns the (blocking) socket, or -1. */
#define TCP_CONNECT_TIMEOUT_MS 5000
int tcp_connect(const char *ip, uint16_t port, int timeout_ms);
void tcp_close(int fd);

#endif
