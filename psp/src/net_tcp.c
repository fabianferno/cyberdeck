#include "net_tcp.h"

#include <arpa/inet.h>
#include <fcntl.h>
#include <netinet/in.h>
#include <netinet/tcp.h>
#include <string.h>
#include <sys/select.h>
#include <sys/socket.h>
#include <sys/time.h>
#include <unistd.h>

int tcp_connect(const char *ip, uint16_t port, int timeout_ms)
{
    struct sockaddr_in addr;
    memset(&addr, 0, sizeof addr);
    addr.sin_family = AF_INET;
    addr.sin_port = htons(port);
    addr.sin_addr.s_addr = inet_addr(ip);
    if (addr.sin_addr.s_addr == (in_addr_t)-1) return -1;

    int fd = socket(AF_INET, SOCK_STREAM, 0);
    if (fd < 0) return -1;

    /* Non-blocking connect bounded by select(), so an unreachable hub cannot
     * freeze the UI for the stack's own (minute-long) connect timeout. The
     * errno of the first connect() is not trusted (the PSP's inet errno
     * values differ from newlib's): any outcome is settled by select +
     * SO_ERROR. */
    int flags = fcntl(fd, F_GETFL, 0);
    int nonblock = flags >= 0 && fcntl(fd, F_SETFL, flags | O_NONBLOCK) == 0;
    if (connect(fd, (struct sockaddr *)&addr, sizeof addr) != 0) {
        fd_set wr;
        struct timeval tv;
        int err = 0;
        socklen_t len = sizeof err;
        FD_ZERO(&wr);
        FD_SET(fd, &wr);
        tv.tv_sec = timeout_ms / 1000;
        tv.tv_usec = (timeout_ms % 1000) * 1000;
        if (!nonblock || select(fd + 1, NULL, &wr, NULL, &tv) != 1 ||
            getsockopt(fd, SOL_SOCKET, SO_ERROR, &err, &len) != 0 || err != 0) {
            close(fd);
            return -1;
        }
    }
    if (nonblock) fcntl(fd, F_SETFL, flags); /* the rest of the code expects blocking I/O */

    /* We batch writes ourselves (one send per frame), so Nagle only adds delay. */
    int one = 1;
    setsockopt(fd, IPPROTO_TCP, TCP_NODELAY, &one, sizeof one);
    return fd;
}

void tcp_close(int fd)
{
    if (fd >= 0) close(fd);
}
