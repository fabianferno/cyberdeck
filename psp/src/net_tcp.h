#ifndef DECK_NET_TCP_H
#define DECK_NET_TCP_H

#include <stdint.h>

/* Opens a TCP connection to a dotted-quad IPv4 address with TCP_NODELAY set.
 * Returns the socket, or -1. */
int tcp_connect(const char *ip, uint16_t port);
void tcp_close(int fd);

#endif
