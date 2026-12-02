#include "termclient.h"

#include <stdio.h>
#include <string.h>

#include "font.h"
#include "plat.h"

#define A(fg, bg) DECK_ATTR(fg, bg, 0)

void tc_init(term_client *t, deck_link *link, uint8_t chan)
{
    memset(t, 0, sizeof *t);
    t->link = link;
    t->chan = chan;
    t->state = TC_OPENING;
    t->kbd_visible = 1;
    t->rtt_ms = -1;
    screen_init(&t->scr, DECK_GRID_COLS, TC_VIEW_ROWS, A(PAL_FG, PAL_BG));
    line_init(&t->line);
    kbd_init(&t->kbd);
    t->window_start = t->last_tx = plat_now_us();
}

static int flush(term_client *t)
{
    if (t->link->tx_len == 0 && !t->link->tx_overflow) return 0;
    t->last_tx = plat_now_us();
    return deck_flush(t->link);
}

static void notice(term_client *t, const char *text, size_t n)
{
    if (n >= sizeof t->notice) n = sizeof t->notice - 1;
    memcpy(t->notice, text, n);
    t->notice[n] = 0;
    t->notice_until = plat_now_us() + 4000000u;
}

void tc_notice(term_client *t, const char *text) { notice(t, text, strlen(text)); }

int tc_open(term_client *t)
{
    deck_put_open(t->link, t->chan, DECK_KIND_TERM);
    return flush(t);
}

int tc_resume(term_client *t)
{
    uint64_t now = plat_now_us();
    t->ping_outstanding = 0;
    t->rtt_ms = -1;
    t->window_start = t->last_tx = now;
    t->window_bytes = 0;
    if (!t->have_session) {
        t->state = TC_OPENING;
        return tc_open(t);
    }
    t->resuming = 1;
    deck_put_resume(t->link, t->session_id);
    return flush(t);
}

int tc_on_frame(term_client *t, const uint8_t *plain, size_t n, size_t wire_n)
{
    size_t off = 0;
    deck_msg m;
    int rc, screen_msg = 0;
    uint16_t ack = 0;

    t->window_bytes += (uint32_t)wire_n;
    while ((rc = deck_next_msg(plain, n, &off, &m)) == 1) {
        if (m.type == DECK_PONG) {
            if (m.len == 4 && t->ping_outstanding && deck_le32(m.payload) == t->ping_stamp) {
                t->rtt_ms = (int)((plat_now_us() - t->ping_sent_at) / 1000u);
                t->ping_outstanding = 0;
            }
            continue;
        }
        if (m.type == DECK_PING) { /* answer the hub's keepalive */
            if (m.len == 4) deck_put_pong(t->link, m.chan, deck_le32(m.payload));
            continue;
        }
        if (m.type == DECK_SESSION) {
            if (m.len != 17 || m.payload[16] > 1) return TC_ERROR;
            int was_resuming = t->resuming, resumed = m.payload[16];
            memcpy(t->session_id, m.payload, 16);
            t->have_session = 1;
            t->resuming = 0;
            if (was_resuming && resumed) {
                t->resumes++;
                notice(t, "link back: same shell", 21);
            } else if (was_resuming) {
                /* The hub dropped the old session (expired or restarted). */
                notice(t, "old session gone: new shell", 27);
                screen_init(&t->scr, DECK_GRID_COLS, TC_VIEW_ROWS, A(PAL_FG, PAL_BG));
                t->state = TC_OPENING;
                deck_put_open(t->link, t->chan, DECK_KIND_TERM);
            }
            continue;
        }
        if (m.chan != t->chan) continue;
        switch (m.type) {
        case DECK_SCREEN_FULL:
        case DECK_SCREEN_DIFF:
            rc = m.type == DECK_SCREEN_FULL ? screen_apply_full(&t->scr, m.payload, m.len)
                                            : screen_apply_diff(&t->scr, m.payload, m.len);
            if (rc == SCREEN_BAD) return TC_ERROR;
            ack = t->scr.have_seq ? t->scr.seq : 0; /* RESYNC: ACK what we hold */
            screen_msg = 1;
            t->state = TC_OPEN;
            t->frames++;
            break;
        case DECK_MACROS:
            if (deck_parse_macros(m.payload, m.len, t->macros, &t->n_macros) != 0) return TC_ERROR;
            if (t->menu_sel >= t->n_macros) t->menu_sel = 0;
            break;
        case DECK_CURSOR:
            if (screen_apply_cursor(&t->scr, m.payload, m.len) != SCREEN_OK) return TC_ERROR;
            break;
        case DECK_NOTIFY:
            if (m.len >= 2 && (size_t)m.payload[1] + 2 == m.len) {
                notice(t, (const char *)m.payload + 2, m.payload[1]);
                if (m.payload[1] == 12 && memcmp(m.payload + 2, "shell exited", 12) == 0) t->state = TC_CLOSED;
                /* The shell ended while we were away: its notice was lost. */
                if (m.payload[1] == 22 && memcmp(m.payload + 2, "term: channel not open", 22) == 0)
                    t->state = TC_CLOSED;
                if (m.payload[0] == 2 && t->state == TC_OPENING) t->state = TC_CLOSED; /* open refused */
            }
            break;
        default:
            break;
        }
    }
    if (rc < 0) return TC_ERROR;
    if (screen_msg) deck_put_ack(t->link, t->chan, ack);
    return flush(t) == 0 ? TC_OK : TC_ERROR;
}

static void put_key(term_client *t, uint8_t key, uint8_t mods)
{
    deck_put_input_key(t->link, t->chan, key, mods);
    if (t->link->tx_len > DECK_TX_MAX - 16) flush(t); /* long pastes span frames */
}

int tc_type_text(term_client *t, const char *s)
{
    for (; *s; s++) {
        if (t->raw) put_key(t, (uint8_t)*s, 0);
        else if (line_insert(&t->line, *s) != 0) return -1;
    }
    return flush(t);
}

int tc_enter(term_client *t)
{
    if (t->raw) {
        put_key(t, 0x0D, 0);
    } else {
        deck_put_input_line(t->link, t->chan, t->line.buf, (size_t)t->line.len);
        line_commit(&t->line);
    }
    return flush(t);
}

/* Line mode TAB: hand the typed text to the shell as keys, then TAB, so the
 * shell's own completion works. The shell now holds the partial line; what
 * is typed next is appended to it on ENTER. */
static void tab_complete(term_client *t)
{
    for (int i = 0; i < t->line.len; i++) put_key(t, (uint8_t)t->line.buf[i], 0);
    put_key(t, 0x09, 0);
    line_clear(&t->line);
}

static void activate(term_client *t, kb_key k)
{
    switch (k.kind) {
    case KB_CHAR:
        if (t->raw) put_key(t, (uint8_t)k.ch, 0);
        else line_insert(&t->line, k.ch);
        break;
    case KB_TAB:
        if (t->raw) put_key(t, 0x09, 0);
        else tab_complete(t);
        break;
    case KB_ESC: put_key(t, 0x1B, 0); break;
    case KB_CTRL_C:
        put_key(t, 'c', 0x01);
        if (!t->raw) line_clear(&t->line);
        break;
    case KB_UP:
        if (t->raw) put_key(t, 0x80, 0);
        else line_history_prev(&t->line);
        break;
    case KB_LAYER: kbd_next_layer(&t->kbd); break;
    case KB_ENTER: tc_enter(t); break;
    }
}

/* Macros menu: the d-pad picks (column-major, 4 per column), ✕ types the
 * macro into the line editor (raw mode: sends it as keys) without ENTER, so
 * it can be checked or edited before START runs it. △ or ○ closes. */
static int menu_buttons(term_client *t, unsigned p)
{
    int s = t->menu_sel, n = t->n_macros;
    if ((p & BTN_UP) && s % TC_MENU_ROWS > 0) s--;
    if ((p & BTN_DOWN) && s % TC_MENU_ROWS < TC_MENU_ROWS - 1 && s + 1 < n) s++;
    if ((p & BTN_LEFT) && s >= TC_MENU_ROWS) s -= TC_MENU_ROWS;
    if (p & BTN_RIGHT) {
        if (s + TC_MENU_ROWS < n) s += TC_MENU_ROWS;
        else if ((s / TC_MENU_ROWS + 1) * TC_MENU_ROWS < n) s = n - 1; /* shorter last column */
    }
    t->menu_sel = s;
    if ((p & BTN_CROSS) && s < n) {
        t->menu = 0;
        if (tc_type_text(t, t->macros[s].text) != 0) notice(t, "line full", 9);
    }
    if (p & (BTN_TRIANGLE | BTN_CIRCLE)) t->menu = 0;
    return flush(t) == 0 ? TC_OK : TC_ERROR;
}

int tc_on_buttons(term_client *t, unsigned p)
{
    if (t->menu) return menu_buttons(t, p);
    if (p & BTN_TRIANGLE) {
        t->menu = 1;
        return TC_OK;
    }
    if (t->state == TC_CLOSED && (p & BTN_START)) {
        /* A new shell in the same session. */
        t->state = TC_OPENING;
        t->notice[0] = 0;
        screen_init(&t->scr, DECK_GRID_COLS, TC_VIEW_ROWS, A(PAL_FG, PAL_BG));
        return tc_open(t);
    }
    if (p & BTN_SELECT) t->raw = !t->raw;
    if (t->kbd_visible) {
        if (p & BTN_UP) kbd_move(&t->kbd, 0, -1);
        if (p & BTN_DOWN) kbd_move(&t->kbd, 0, 1);
        if (p & BTN_LEFT) kbd_move(&t->kbd, -1, 0);
        if (p & BTN_RIGHT) kbd_move(&t->kbd, 1, 0);
        if (p & BTN_CROSS) activate(t, kbd_selected(&t->kbd));
        if (p & BTN_CIRCLE) t->kbd_visible = 0;
    } else {
        /* Keyboard hidden: the d-pad edits (line mode) or sends arrows (raw). */
        if (t->raw) {
            if (p & BTN_UP) put_key(t, 0x80, 0);
            if (p & BTN_DOWN) put_key(t, 0x81, 0);
            if (p & BTN_LEFT) put_key(t, 0x82, 0);
            if (p & BTN_RIGHT) put_key(t, 0x83, 0);
        } else {
            if (p & BTN_UP) line_history_prev(&t->line);
            if (p & BTN_DOWN) line_history_next(&t->line);
            if (p & BTN_LEFT) line_left(&t->line);
            if (p & BTN_RIGHT) line_right(&t->line);
        }
        if (p & BTN_CROSS) t->kbd_visible = 1;
        if (p & BTN_CIRCLE) {
            flush(t);
            return TC_LEAVE;
        }
    }
    if (p & BTN_SQUARE) {
        if (t->raw) put_key(t, 0x7F, 0);
        else line_backspace(&t->line);
    }
    if (p & BTN_START) tc_enter(t);
    if (p & BTN_L) {
        if (t->raw) put_key(t, 0x82, 0);
        else line_history_prev(&t->line);
    }
    if (p & BTN_R) {
        if (t->raw) put_key(t, 0x83, 0);
        else tab_complete(t);
    }
    return flush(t) == 0 ? TC_OK : TC_ERROR;
}

int tc_tick(term_client *t)
{
    uint64_t now = plat_now_us();
    if (now - t->window_start >= 1000000u) {
        t->kbps10 = (uint32_t)((uint64_t)t->window_bytes * 10u * 1000000u / (now - t->window_start) / 1024u);
        t->window_bytes = 0;
        t->window_start = now;
    }
    /* Keepalive and RTT probe (at once while the RTT is unknown); the hub
     * drops links silent for 15 s. */
    if (!t->ping_outstanding && (t->rtt_ms < 0 || now - t->last_tx >= TC_PING_IDLE_US)) {
        t->ping_stamp = (uint32_t)(now / 1000u);
        t->ping_sent_at = now;
        t->ping_outstanding = 1;
        deck_put_ping(t->link, 0, t->ping_stamp);
    } else if (t->ping_outstanding && now - t->ping_sent_at > 2 * TC_PING_IDLE_US) {
        t->ping_outstanding = 0; /* lost? try again; the idle timeout catches a dead link */
    }
    return flush(t) == 0 ? TC_OK : TC_ERROR;
}

static void draw_editor(term_client *t, deck_frame *f)
{
    const int row = TC_EDIT_ROW, width = DECK_GRID_COLS - 2;
    ui_fill(f, 0, row, DECK_GRID_COLS, A(PAL_FG, PAL_BG));
    ui_bg(f, 0, row, DECK_GRID_COLS, PAL_SEL_BG);
    ui_text(f, 0, row, t->raw ? "\x81" : ">", A(PAL_ACCENT, PAL_BG));
    if (t->raw) {
        ui_text(f, 2, row, "keys go straight to the shell", A(PAL_FAINT, PAL_BG));
        return;
    }
    /* Scroll so the cursor stays visible. */
    int start = t->line.cur >= width ? t->line.cur - width + 1 : 0;
    for (int i = 0; i < width && start + i <= t->line.len; i++) {
        int pos = start + i;
        deck_cell *c = &f->cells[row][2 + i];
        c->ch = pos < t->line.len ? (uint8_t)t->line.buf[pos] : ' ';
        c->attr = pos == t->line.cur ? DECK_ATTR(PAL_INK, PAL_ACCENT, 0) : A(PAL_FG, PAL_BG);
        if (pos == t->line.cur) f->bg_full[row][2 + i] = 0;
    }
}

static const char *hints(const term_client *t)
{
    if (t->menu) return t->n_macros ? "\x8e\x8f\x90\x91 PICK \x87INSERT \x88/\x83" "CLOSE" : "\x88/\x83" "CLOSE";
    if (t->kbd_visible)
        return t->raw ? "\x87KEY \x89" "BKSP \x83HIDE \x88MACRO START:ENTER L/R:\x90\x91 SEL:LINE"
                      : "\x87KEY \x89" "BKSP \x83HIDE \x88MACRO START:ENTER L:HIST R:TAB SEL:RAW";
    return t->raw ? "\x8e\x8f\x90\x91 ARROWS \x87KEYS \x88MACRO \x83LEAVE START:ENTER SEL:LINE"
                  : "\x8e\x8f HIST \x90\x91 CURSOR \x87KEYS \x88MACRO \x83LEAVE START:ENTER SEL:RAW";
}

/* The macros menu, in the keyboard's rows. */
static void draw_menu(const term_client *t, deck_frame *f)
{
    for (int r = 0; r < TC_MENU_ROWS; r++) ui_fill(f, 0, TC_KBD_ROW + r, DECK_GRID_COLS, A(PAL_FG, PAL_BG));
    if (t->n_macros == 0) {
        ui_text(f, 1, TC_KBD_ROW, "no macros on this hub", A(PAL_DIM, PAL_BG));
        ui_text(f, 1, TC_KBD_ROW + 1, "add [[macro]] label/text entries to hub.toml", A(PAL_FAINT, PAL_BG));
        return;
    }
    for (int i = 0; i < t->n_macros; i++) {
        int col = (i / TC_MENU_ROWS) * TC_MENU_COL_W, row = TC_KBD_ROW + i % TC_MENU_ROWS;
        int sel = i == t->menu_sel;
        uint8_t attr = sel ? DECK_ATTR(PAL_INK, PAL_ACCENT, 1) : A(PAL_FG, PAL_BG);
        ui_fill(f, col, row, TC_MENU_COL_W - 1, attr);
        ui_text(f, col, row, sel ? "\x81" : " ", attr);
        ui_text(f, col + 2, row, t->macros[i].label, attr);
    }
}

void tc_compose(term_client *t, deck_frame *f, ui_status *st)
{
    ui_clear(f);
    st->tab = TAB_TERM;
    st->delta_cells = t->scr.changed;
    st->kbps10 = t->kbps10;
    st->rtt_ms = t->rtt_ms;
    ui_status_bar(f, st);

    int rows = t->scr.rows < TC_VIEW_ROWS ? t->scr.rows : TC_VIEW_ROWS;
    ui_blit_screen(f, &t->scr, UI_CONTENT_ROW, rows);

    /* Label row: mode, or a notice from the hub. */
    const int lr = TC_LABEL_ROW;
    for (int c = 0; c < DECK_GRID_COLS; c++) {
        f->cells[lr][c].ch = G_HLINE;
        f->cells[lr][c].attr = A(PAL_BORDER, PAL_BG);
    }
    if (t->menu) {
        int c = ui_text(f, 1, lr, " MACROS ", A(PAL_ACCENT, PAL_BG));
        if (t->n_macros) {
            /* The selected command, cut to the row. */
            char shown[DECK_GRID_COLS];
            int room = DECK_GRID_COLS - c - 2;
            if (room >= (int)sizeof shown) room = (int)sizeof shown - 1;
            const char *text = t->macros[t->menu_sel].text;
            size_t len = strlen(text);
            if (room > 1 && len > (size_t)room) {
                memcpy(shown, text, (size_t)room - 1);
                shown[room - 1] = (char)0xA3; /* … */
                shown[room] = 0;
            } else {
                snprintf(shown, sizeof shown, "%s", text);
            }
            c = ui_text(f, c, lr, shown, A(PAL_FG, PAL_BG));
            ui_text(f, c, lr, " ", A(PAL_FG, PAL_BG));
        }
    } else if (t->notice[0] && plat_now_us() < t->notice_until) {
        int c = ui_text(f, 1, lr, " ", A(PAL_WARN, PAL_BG));
        c = ui_text(f, c, lr, t->notice, A(PAL_WARN, PAL_BG));
        ui_text(f, c, lr, " ", A(PAL_WARN, PAL_BG));
    } else if (t->state == TC_OPENING) {
        ui_text(f, 1, lr, " OPENING SHELL\xa3 ", A(PAL_DIM, PAL_BG));
    } else if (t->state == TC_CLOSED) {
        ui_text(f, 1, lr, " SHELL CLOSED \xa2 START: NEW SHELL ", A(PAL_ERR, PAL_BG));
    } else {
        ui_text(f, 1, lr, t->raw ? " RAW MODE \xa2 KEYS SENT LIVE " : " LINE MODE \xa2 LOCAL ECHO ",
                A(t->raw ? PAL_WARN : PAL_FAINT, PAL_BG));
    }
    draw_editor(t, f);
    if (t->menu) draw_menu(t, f);
    else if (t->kbd_visible) kbd_draw(&t->kbd, f, TC_KBD_ROW);
    ui_hint_bar(f, hints(t), t->badge);
}
