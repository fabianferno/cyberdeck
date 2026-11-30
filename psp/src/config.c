#include "config.h"

#include <stdio.h>
#include <string.h>

static int is_space(char c) { return c == ' ' || c == '\t' || c == '\r'; }

/* Parses a decimal number in [lo, hi]; the whole string must be digits. */
static int parse_num(const char *s, size_t n, long lo, long hi, long *out)
{
    long v = 0;
    if (n == 0 || n > 6) return -1;
    for (size_t i = 0; i < n; i++) {
        if (s[i] < '0' || s[i] > '9') return -1;
        v = v * 10 + (s[i] - '0');
    }
    if (v < lo || v > hi) return -1;
    *out = v;
    return 0;
}

static int valid_ipv4(const char *s, size_t n)
{
    int parts = 0;
    size_t i = 0;
    while (i < n) {
        size_t start = i;
        long v;
        while (i < n && s[i] != '.') i++;
        if (i - start > 3 || parse_num(s + start, i - start, 0, 255, &v) != 0) return 0;
        parts++;
        if (i < n) {
            i++; /* skip the dot */
            if (i == n) return 0;
        }
    }
    return parts == 4;
}

int config_parse(const char *text, size_t len, deck_config *cfg, char *err, size_t err_cap)
{
    memset(cfg, 0, sizeof *cfg);
    cfg->port = 7878;
    cfg->profile = 1;

    size_t pos = 0;
    int line_no = 0;
    while (pos < len) {
        const char *line = text + pos;
        size_t n = 0;
        while (pos + n < len && line[n] != '\n') n++;
        pos += n + 1;
        line_no++;

        while (n > 0 && is_space(line[0])) line++, n--;
        while (n > 0 && is_space(line[n - 1])) n--;
        if (n == 0 || line[0] == '#') continue;

        size_t eq = 0;
        while (eq < n && line[eq] != '=') eq++;
        if (eq == n) {
            snprintf(err, err_cap, "deck.cfg line %d: expected key=value", line_no);
            return -1;
        }
        size_t klen = eq, vlen = n - eq - 1;
        const char *val = line + eq + 1;
        while (klen > 0 && is_space(line[klen - 1])) klen--;
        while (vlen > 0 && is_space(val[0])) val++, vlen--;

        long num;
        if (klen == 4 && memcmp(line, "host", 4) == 0) {
            if (vlen >= sizeof cfg->host || !valid_ipv4(val, vlen)) {
                snprintf(err, err_cap, "deck.cfg line %d: host must be an IPv4 address", line_no);
                return -1;
            }
            memcpy(cfg->host, val, vlen);
            cfg->host[vlen] = 0;
        } else if (klen == 4 && memcmp(line, "port", 4) == 0) {
            if (parse_num(val, vlen, 1, 65535, &num) != 0) {
                snprintf(err, err_cap, "deck.cfg line %d: port must be 1-65535", line_no);
                return -1;
            }
            cfg->port = (uint16_t)num;
        } else if (klen == 10 && memcmp(line, "bench_port", 10) == 0) {
            if (parse_num(val, vlen, 1, 65535, &num) != 0) {
                snprintf(err, err_cap, "deck.cfg line %d: bench_port must be 1-65535", line_no);
                return -1;
            }
            cfg->bench_port = (uint16_t)num;
        } else if (klen == 7 && memcmp(line, "profile", 7) == 0) {
            if (parse_num(val, vlen, 1, 10, &num) != 0) {
                snprintf(err, err_cap, "deck.cfg line %d: profile must be 1-10", line_no);
                return -1;
            }
            cfg->profile = (int)num;
        } else {
            snprintf(err, err_cap, "deck.cfg line %d: unknown setting", line_no);
            return -1;
        }
    }
    if (cfg->host[0] == 0) {
        snprintf(err, err_cap, "deck.cfg: host= is missing");
        return -1;
    }
    return 0;
}
