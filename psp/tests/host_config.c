/* Host tests for the deck.cfg parser (make test). */
#include <stdio.h>
#include <string.h>

#include "config.h"

static int failures;

static void expect(const char *what, int cond)
{
    if (!cond) failures++;
    printf("%s  %s\n", cond ? "ok  " : "FAIL", what);
}

static int parse(const char *text, deck_config *cfg)
{
    char err[80];
    return config_parse(text, strlen(text), cfg, err, sizeof err);
}

int main(void)
{
    deck_config c;

    expect("full file parses", parse("# hub\nhost=192.168.1.20\nport=9000\nprofile=2\n", &c) == 0);
    expect("host read", strcmp(c.host, "192.168.1.20") == 0);
    expect("port read", c.port == 9000);
    expect("profile read", c.profile == 2);

    expect("host only parses", parse("host=10.0.0.5", &c) == 0);
    expect("port defaults to 7878 (the hub)", c.port == 7878);
    expect("bench_port defaults to off", c.bench_port == 0);
    expect("profile defaults to 1", c.profile == 1);

    expect("CRLF, spaces and blank lines tolerated", parse("\r\n  host = 10.0.0.5 \r\nport=1\r\n", &c) == 0);
    expect("host trimmed", strcmp(c.host, "10.0.0.5") == 0);
    expect("max-length address fits", parse("host=255.255.255.255", &c) == 0 && strlen(c.host) == 15);

    expect("bench_port read", parse("host=10.0.0.5\nbench_port=7879", &c) == 0 && c.bench_port == 7879);
    expect("bench_port 0 rejected", parse("host=10.0.0.5\nbench_port=0", &c) != 0);
    expect("missing host rejected", parse("port=7879\n", &c) != 0);
    expect("empty file rejected", parse("", &c) != 0);
    expect("hostname rejected (no DNS yet)", parse("host=hub.example.com", &c) != 0);
    expect("octet over 255 rejected", parse("host=192.168.1.256", &c) != 0);
    expect("three octets rejected", parse("host=192.168.1", &c) != 0);
    expect("trailing dot rejected", parse("host=192.168.1.2.", &c) != 0);
    expect("over-long host rejected", parse("host=192.168.100.1000", &c) != 0);
    expect("port 0 rejected", parse("host=10.0.0.5\nport=0", &c) != 0);
    expect("port 65536 rejected", parse("host=10.0.0.5\nport=65536", &c) != 0);
    expect("non-numeric port rejected", parse("host=10.0.0.5\nport=79a", &c) != 0);
    expect("profile 0 rejected", parse("host=10.0.0.5\nprofile=0", &c) != 0);
    expect("unknown key rejected", parse("host=10.0.0.5\nhots=1", &c) != 0);
    expect("line without = rejected", parse("host=10.0.0.5\nport", &c) != 0);

    if (failures) {
        printf("\n%d config check(s) FAILED\n", failures);
        return 1;
    }
    printf("\nall config checks passed\n");
    return 0;
}
