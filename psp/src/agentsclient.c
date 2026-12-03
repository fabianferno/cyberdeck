#include "agentsclient.h"

#include <stdio.h>
#include <string.h>

#include "font.h"
#include "plat.h"
#include "termclient.h" /* BTN_* */

#define A(fg, bg) DECK_ATTR(fg, bg, 0)
#define B(fg, bg) DECK_ATTR(fg, bg, 1)

static const char *const STATE_WORD[5] = {"RUN", "IDLE", "WAIT", "FAIL", "DONE"};
static const uint8_t STATE_GLYPH[5] = {G_RUN, G_IDLE, G_WAIT, G_FAIL, G_DONE};
static const uint8_t STATE_COLOR[5] = {PAL_ACCENT, PAL_DIM, PAL_WARN, PAL_ERR, PAL_FG};

void ac_init(agents_client *a, deck_link *link, uint8_t chan)
{
    memset(a, 0, sizeof *a);
    a->link = link;
    a->chan = chan;
    line_init(&a->edit);
    kbd_init(&a->kbd);
}

static int flush(agents_client *a)
{
    if (a->link->tx_len == 0 && !a->link->tx_overflow) return 0;
    return deck_flush(a->link);
}

static void notice(agents_client *a, uint8_t level, const char *text)
{
    snprintf(a->notice, sizeof a->notice, "%s", text);
    a->notice_level = level;
    a->notice_until = plat_now_us() + 5000000u;
    a->notice_seq++;
}

int ac_open(agents_client *a)
{
    a->open = 0;
    a->n_agents = 0;
    a->n_queue = 0;
    if (a->view == AC_APPROVAL) a->view = AC_LIST;
    a->holding = 0;
    deck_put_open(a->link, a->chan, DECK_KIND_AGENTS);
    return flush(a);
}

static ac_pending *find_approval(agents_client *a, uint16_t id)
{
    for (int i = 0; i < a->n_queue; i++)
        if (a->queue[i].a.id == id) return &a->queue[i];
    return NULL;
}

static void remove_approval(agents_client *a, uint16_t id)
{
    for (int i = 0; i < a->n_queue; i++) {
        if (a->queue[i].a.id != id) continue;
        memmove(&a->queue[i], &a->queue[i + 1], (size_t)(a->n_queue - i - 1) * sizeof a->queue[0]);
        a->n_queue--;
        break;
    }
    if (a->shown == id && (a->view == AC_APPROVAL || a->view == AC_NOTE)) {
        a->view = AC_LIST;
        a->holding = 0;
        a->note[0] = 0;
    }
}

static const char *agent_name(const agents_client *a, uint8_t id)
{
    for (int i = 0; i < a->n_agents; i++)
        if (a->agents[i].id == id) return a->agents[i].name;
    return "agent";
}

static int agent_has_approval(const agents_client *a, uint8_t id)
{
    for (int i = 0; i < a->n_queue; i++)
        if (a->queue[i].a.agent == id) return i;
    return -1;
}

int ac_on_frame(agents_client *a, const uint8_t *plain, size_t n)
{
    static deck_approval ap; /* large: keep off the stack */
    deck_agent ag;
    size_t off = 0;
    deck_msg m;
    int rc;
    while ((rc = deck_next_msg(plain, n, &off, &m)) == 1) {
        if (m.chan != a->chan) continue;
        switch (m.type) {
        case DECK_AGENT_LIST:
            if (deck_parse_agent_list(m.payload, m.len, a->agents, DECK_MAX_AGENTS, &a->n_agents) != 0)
                return AC_ERROR;
            a->open = 1;
            if (a->sel >= a->n_agents) a->sel = a->n_agents ? a->n_agents - 1 : 0;
            break;
        case DECK_AGENT_UPDATE: {
            if (deck_parse_agent_update(m.payload, m.len, &ag) != 0) return AC_ERROR;
            int i = 0;
            while (i < a->n_agents && a->agents[i].id != ag.id) i++;
            if (i == a->n_agents) {
                if (a->n_agents == DECK_MAX_AGENTS) break;
                a->n_agents++;
            }
            a->agents[i] = ag;
            break;
        }
        case DECK_APPROVAL_REQ: {
            if (deck_parse_approval_req(m.payload, m.len, &ap) != 0) return AC_ERROR;
            ac_pending *p = find_approval(a, ap.id);
            if (!p) {
                if (a->n_queue == AC_MAX_QUEUE) break; /* the hub resends it after a reconnect */
                p = &a->queue[a->n_queue++];
                p->received = plat_now_us();
            }
            p->a = ap;
            break;
        }
        case DECK_APPROVAL_DONE: {
            uint16_t id;
            uint8_t outcome;
            if (deck_parse_approval_done(m.payload, m.len, &id, &outcome) != 0) return AC_ERROR;
            remove_approval(a, id);
            break;
        }
        case DECK_NOTIFY: {
            uint8_t level;
            char text[DECK_MAX_NOTIFY + 1];
            if (deck_parse_notify(m.payload, m.len, &level, text) != 0) return AC_ERROR;
            notice(a, level, text);
            break;
        }
        case DECK_SCREEN_FULL: /* the answer to DETAIL_REQ */
            if (screen_apply_full(&a->detail, m.payload, m.len) != SCREEN_OK) return AC_ERROR;
            a->detail_ready = 1;
            break;
        default:
            break;
        }
    }
    return rc < 0 ? AC_ERROR : AC_OK;
}

/* ---- actions ---- */

static void open_dialog(agents_client *a, int qi)
{
    if (qi < 0 || qi >= a->n_queue) return;
    a->shown = a->queue[qi].a.id;
    a->view = AC_APPROVAL;
    a->holding = 0;
    a->note[0] = 0;
}

static void request_detail(agents_client *a, uint8_t what, uint16_t id)
{
    a->back_view = a->view;
    a->view = AC_DETAIL;
    a->detail_ready = 0;
    deck_put_detail_req(a->link, a->chan, what, id);
}

static void decide(agents_client *a, uint8_t decision)
{
    static const char *const DONE_TEXT[3] = {"denied", "approved", "snoozed 10 min"};
    char text[DECK_MAX_NOTIFY + 1];
    ac_pending *p = find_approval(a, a->shown);
    if (!p) return;
    deck_put_approval_resp(a->link, a->chan, a->shown, decision, a->note, strlen(a->note));
    snprintf(text, sizeof text, "%s: %.40s", DONE_TEXT[decision], p->a.title);
    notice(a, 0, text);
    remove_approval(a, a->shown); /* the hub confirms with APPROVAL_DONE */
}

static void start_edit(agents_client *a, int view, const char *initial)
{
    line_init(&a->edit);
    for (const char *p = initial; *p; p++) line_insert(&a->edit, *p);
    kbd_init(&a->kbd);
    a->back_view = a->view;
    a->view = view;
}

static void finish_edit(agents_client *a)
{
    if (a->view == AC_NOTE) {
        snprintf(a->note, sizeof a->note, "%s", a->edit.buf);
        a->view = AC_APPROVAL;
    } else {
        if (a->edit.len > 0 && a->sel < a->n_agents)
            deck_put_agent_cmd(a->link, a->chan, a->agents[a->sel].id, a->edit.buf, (size_t)a->edit.len);
        a->view = AC_LIST;
    }
}

static void on_edit_buttons(agents_client *a, unsigned p)
{
    if (p & BTN_UP) kbd_move(&a->kbd, 0, -1);
    if (p & BTN_DOWN) kbd_move(&a->kbd, 0, 1);
    if (p & BTN_LEFT) kbd_move(&a->kbd, -1, 0);
    if (p & BTN_RIGHT) kbd_move(&a->kbd, 1, 0);
    if (p & BTN_L) line_left(&a->edit);
    if (p & BTN_R) line_right(&a->edit);
    if (p & BTN_SQUARE) line_backspace(&a->edit);
    if (p & BTN_CROSS) {
        kb_key k = kbd_selected(&a->kbd);
        switch (k.kind) {
        case KB_CHAR: line_insert(&a->edit, k.ch); break;
        case KB_LAYER: kbd_next_layer(&a->kbd); break;
        case KB_CTRL_C: line_clear(&a->edit); break;
        case KB_ENTER: finish_edit(a); return;
        default: break;
        }
    }
    if (p & BTN_START) {
        finish_edit(a);
        return;
    }
    if (p & BTN_CIRCLE) a->view = a->view == AC_NOTE ? AC_APPROVAL : AC_LIST;
}

int ac_on_buttons(agents_client *a, unsigned p, unsigned held)
{
    switch (a->view) {
    case AC_LIST:
        if (p & BTN_UP && a->sel > 0) a->sel--;
        if (p & BTN_DOWN && a->sel + 1 < a->n_agents) a->sel++;
        if (a->sel < a->n_agents) {
            uint8_t id = a->agents[a->sel].id;
            if (p & BTN_CROSS) {
                int qi = agent_has_approval(a, id);
                if (qi >= 0) open_dialog(a, qi);
                else request_detail(a, DECK_DETAIL_AGENT, id);
            } else if (p & BTN_TRIANGLE) {
                request_detail(a, DECK_DETAIL_AGENT, id);
            } else if (p & BTN_SQUARE) {
                start_edit(a, AC_COMMAND, "");
            }
        }
        if (p & BTN_SELECT) { /* oldest pending approval */
            if (a->n_queue > 0) open_dialog(a, 0);
            else notice(a, 0, "no approvals waiting");
        }
        if (p & (BTN_L | BTN_R)) return AC_TO_TERM;
        if (p & BTN_CIRCLE) return AC_LEAVE;
        break;
    case AC_APPROVAL: {
        ac_pending *ap = find_approval(a, a->shown);
        if (!ap) {
            a->view = AC_LIST;
            break;
        }
        if (p & BTN_CROSS) {
            if (ap->a.prod) {
                a->holding = 1;
                a->hold_start = plat_now_us();
            } else {
                decide(a, DECK_APPROVE);
            }
        } else if (a->holding && !(held & BTN_CROSS)) {
            a->holding = 0; /* released too early: nothing sent */
        } else if (a->holding && plat_now_us() - a->hold_start >= AC_HOLD_US) {
            a->holding = 0;
            decide(a, DECK_APPROVE);
        } else if (p & BTN_CIRCLE) {
            decide(a, DECK_DENY);
        } else if (p & BTN_START) {
            decide(a, DECK_SNOOZE);
        } else if (p & BTN_TRIANGLE) {
            request_detail(a, DECK_DETAIL_APPROVAL, a->shown);
        } else if (p & BTN_SQUARE) {
            start_edit(a, AC_NOTE, a->note);
        } else if (p & BTN_SELECT) {
            /* next pending approval */
            for (int i = 0; i < a->n_queue; i++)
                if (a->queue[i].a.id == a->shown) {
                    open_dialog(a, (i + 1) % a->n_queue);
                    break;
                }
        }
        break;
    }
    case AC_NOTE:
    case AC_COMMAND:
        on_edit_buttons(a, p);
        break;
    case AC_DETAIL:
        if (p & (BTN_CIRCLE | BTN_CROSS)) a->view = a->back_view == AC_APPROVAL ? AC_APPROVAL : AC_LIST;
        break;
    }
    return flush(a) == 0 ? AC_OK : AC_ERROR;
}

const char *ac_badge(agents_client *a)
{
    if (a->n_queue == 0) return NULL;
    snprintf(a->badge, sizeof a->badge, "%d NEEDS YOU \xa2 SELECT", a->n_queue);
    return a->badge;
}

/* ---- drawing ---- */

static void put(deck_frame *f, int col, int row, uint8_t ch, uint8_t attr)
{
    if (row < 0 || row >= DECK_GRID_ROWS || col < 0 || col >= DECK_GRID_COLS) return;
    f->cells[row][col].ch = ch;
    f->cells[row][col].attr = attr;
}

/* Text cut to at most n columns. */
static int text_n(deck_frame *f, int col, int row, const char *s, int n, uint8_t attr)
{
    for (int i = 0; s[i] && i < n; i++) put(f, col + i, row, (uint8_t)s[i], attr);
    int len = (int)strlen(s);
    return col + (len < n ? len : n);
}

static void hline(deck_frame *f, int row, uint8_t attr)
{
    for (int c = 0; c < DECK_GRID_COLS; c++) put(f, c, row, G_HLINE, attr);
}

static void age(char *out, size_t cap, uint64_t since)
{
    uint64_t s = (plat_now_us() - since) / 1000000u;
    if (s < 60) snprintf(out, cap, "%us", (unsigned)s);
    else if (s < 3600) snprintf(out, cap, "%um", (unsigned)(s / 60));
    else snprintf(out, cap, "%uh", (unsigned)(s / 3600));
}

static void draw_list(agents_client *a, deck_frame *f)
{
    char buf[64];
    int counts[5] = {0};
    for (int i = 0; i < a->n_agents; i++)
        if (a->agents[i].state < 5) counts[a->agents[i].state]++;

    int col = ui_text(f, 1, 1, "AGENTS", B(PAL_ACCENT, PAL_BG));
    if (!a->open) ui_text(f, col + 2, 1, "loading\xa3", A(PAL_DIM, PAL_BG));
    col = DECK_GRID_COLS - 1;
    for (int s = 4; s >= 0; s--) { /* right-aligned "●3 !1 ×1 ✓1 ○1", only non-zero */
        if (!counts[s]) continue;
        snprintf(buf, sizeof buf, "%c%d", (char)STATE_GLYPH[s], counts[s]);
        int n = (int)strlen(buf);
        col -= n;
        ui_text(f, col, 1, buf, A(STATE_COLOR[s], PAL_BG));
        col--;
    }
    hline(f, 2, A(PAL_BORDER, PAL_BG));

    if (a->sel < a->top) a->top = a->sel;
    if (a->sel >= a->top + AC_LIST_ROWS) a->top = a->sel - AC_LIST_ROWS + 1;
    for (int r = 0; r < AC_LIST_ROWS && a->top + r < a->n_agents; r++) {
        const deck_agent *ag = &a->agents[a->top + r];
        int row = AC_LIST_ROW + r, selected = a->top + r == a->sel, st = ag->state < 5 ? ag->state : 1;
        uint8_t bg = selected ? PAL_SEL_BG : PAL_BG;
        ui_fill(f, 0, row, DECK_GRID_COLS, A(PAL_FG, bg));
        if (agent_has_approval(a, ag->id) >= 0) ui_bg(f, 0, row, DECK_GRID_COLS, selected ? PAL_SEL_BG : PAL_WARN_BG);
        if (selected) put(f, 0, row, G_PLAY, A(PAL_ACCENT, bg));
        put(f, 2, row, STATE_GLYPH[st], A(STATE_COLOR[st], bg));
        text_n(f, 4, row, ag->name, DECK_MAX_AGENT_NAME, selected ? B(PAL_FG, bg) : A(PAL_FG, bg));
        text_n(f, 19, row, STATE_WORD[st], 4, A(STATE_COLOR[st], bg));
        text_n(f, 24, row, ag->sum, 36, A(PAL_DIM, bg));
    }
    if (a->n_agents > AC_LIST_ROWS) {
        snprintf(buf, sizeof buf, " %d-%d of %d ", a->top + 1, a->top + AC_LIST_ROWS, a->n_agents);
        ui_text(f, DECK_GRID_COLS - (int)strlen(buf) - 1, 20, buf, A(PAL_FAINT, PAL_BG));
    }

    /* Selected agent panel. */
    hline(f, 21, A(PAL_BORDER, PAL_BG));
    if (a->sel < a->n_agents) {
        const deck_agent *ag = &a->agents[a->sel];
        int st = ag->state < 5 ? ag->state : 1;
        col = ui_text(f, 2, 21, " ", A(PAL_FG, PAL_BG));
        col = ui_text(f, col, 21, ag->name, B(PAL_FG, PAL_BG));
        ui_text(f, col, 21, " ", A(PAL_FG, PAL_BG));
        put(f, 1, 23, STATE_GLYPH[st], A(STATE_COLOR[st], PAL_BG));
        col = ui_text(f, 3, 23, STATE_WORD[st], B(STATE_COLOR[st], PAL_BG));
        ui_text(f, col + 2, 23, ag->sum, A(PAL_FG, PAL_BG));
        int row = 25;
        for (int i = 0; i < a->n_queue && row < 29; i++) {
            if (a->queue[i].a.agent != ag->id) continue;
            put(f, 1, row, G_WAIT, A(PAL_WARN, PAL_BG));
            col = text_n(f, 3, row, a->queue[i].a.title, 48, A(PAL_WARN_TEXT, PAL_BG));
            age(buf, sizeof buf, a->queue[i].received);
            ui_text(f, col + 1, row, buf, A(PAL_WARN_LABEL, PAL_BG));
            row++;
        }
        if (row == 25) ui_text(f, 3, 25, "no approvals waiting", A(PAL_FAINT, PAL_BG));
    }
}

static void draw_dialog(agents_client *a, deck_frame *f)
{
    ac_pending *p = find_approval(a, a->shown);
    if (!p) return;
    const deck_approval *ap = &p->a;
    const int c0 = 1, c1 = 58, r0 = 5, r1 = 27; /* box corners */
    char buf[64], ago[8];
    uint8_t border = A(PAL_WARN, PAL_BG);
    for (int r = r0; r <= r1; r++) {
        for (int c = c0; c <= c1; c++) {
            uint8_t ch = ' ';
            if (r == r0 || r == r1) ch = G_HLINE;
            if (c == c0 || c == c1) ch = G_VLINE;
            if (r == r0 && c == c0) ch = G_CORNER_TL;
            if (r == r0 && c == c1) ch = G_CORNER_TR;
            if (r == r1 && c == c0) ch = G_CORNER_BL;
            if (r == r1 && c == c1) ch = G_CORNER_BR;
            put(f, c, r, ch, border);
            f->bg_full[r][c] = PAL_WARN_BG + 1;
        }
    }
    age(ago, sizeof ago, p->received);
    snprintf(buf, sizeof buf, "%c APPROVAL NEEDED \xa2 %s \xa2 %s", (char)G_WAIT, agent_name(a, ap->agent), ago);
    text_n(f, c0 + 2, r0 + 1, buf, 52, B(PAL_WARN, PAL_BG));
    if (a->n_queue > 1) {
        int i = 0;
        while (i < a->n_queue && a->queue[i].a.id != a->shown) i++;
        snprintf(buf, sizeof buf, "%d/%d", i + 1, a->n_queue);
        ui_text(f, c1 - 1 - (int)strlen(buf), r0 + 1, buf, A(PAL_WARN_LABEL, PAL_BG));
    }
    text_n(f, c0 + 2, r0 + 3, ap->title, 54, B(PAL_WARN_TEXT, PAL_BG));
    for (int i = 0; i < ap->n_kv; i++) {
        text_n(f, c0 + 2, r0 + 5 + i, ap->key[i], 9, A(PAL_WARN_LABEL, PAL_BG));
        text_n(f, c0 + 12, r0 + 5 + i, ap->val[i], 44, A(PAL_FG, PAL_BG));
    }
    if (a->note[0]) {
        int col = ui_text(f, c0 + 2, r0 + 10, "NOTE", A(PAL_WARN_LABEL, PAL_BG));
        text_n(f, col + 6, r0 + 10, a->note, c1 - col - 7, A(PAL_FG, PAL_BG));
    }

    /* Actions, with the button glyphs in their colours. */
    int row = r0 + 13, col = c0 + 2;
    put(f, col, row, G_CROSS, A(PAL_BTN_X, PAL_BG));
    col = ui_text(f, col + 2, row, "APPROVE", B(PAL_FG, PAL_BG)) + 3;
    put(f, col, row, G_IDLE, A(PAL_ERR, PAL_BG));
    col = ui_text(f, col + 2, row, "DENY", A(PAL_FG, PAL_BG)) + 3;
    put(f, col, row, G_TRIANGLE, A(PAL_BTN_TRI, PAL_BG));
    col = ui_text(f, col + 2, row, "VIEW", A(PAL_FG, PAL_BG)) + 3;
    put(f, col, row, G_SQUARE, A(PAL_BTN_SQ, PAL_BG));
    col = ui_text(f, col + 2, row, "NOTE", A(PAL_FG, PAL_BG)) + 3;
    ui_text(f, col, row, "START SNOOZE", A(PAL_DIM, PAL_BG));

    if (ap->prod) {
        ui_text(f, c0 + 2, row + 3, "PROD \xa2 HOLD", B(PAL_ERR, PAL_BG));
        put(f, c0 + 14, row + 3, G_CROSS, A(PAL_BTN_X, PAL_BG));
        ui_text(f, c0 + 16, row + 3, "1s TO CONFIRM", B(PAL_ERR, PAL_BG));
        /* Progress bar of the hold. */
        const int bar = 50;
        int filled = 0;
        if (a->holding) {
            uint64_t held = plat_now_us() - a->hold_start;
            filled = held >= AC_HOLD_US ? bar : (int)(held * (uint64_t)bar / AC_HOLD_US);
        }
        for (int i = 0; i < bar; i++)
            put(f, c0 + 2 + i, row + 5, i < filled ? G_FULL_BLOCK : G_BLOCK1,
                A(i < filled ? PAL_ERR : PAL_WARN_LABEL, PAL_BG));
    }
}

static void draw_editor(agents_client *a, deck_frame *f)
{
    char label[80];
    if (a->view == AC_NOTE) {
        ac_pending *p = find_approval(a, a->shown);
        snprintf(label, sizeof label, " NOTE \xa2 %.44s ", p ? p->a.title : "");
    } else {
        snprintf(label, sizeof label, " COMMAND TO %s ", a->sel < a->n_agents ? a->agents[a->sel].name : "?");
    }
    for (int r = TC_LABEL_ROW; r <= DECK_GRID_ROWS - 2; r++) ui_fill(f, 0, r, DECK_GRID_COLS, A(PAL_FG, PAL_BG));
    hline(f, TC_LABEL_ROW, A(PAL_BORDER, PAL_BG));
    ui_text(f, 1, TC_LABEL_ROW, label, A(PAL_WARN, PAL_BG));
    const int row = TC_EDIT_ROW, width = DECK_GRID_COLS - 2;
    ui_bg(f, 0, row, DECK_GRID_COLS, PAL_SEL_BG);
    put(f, 0, row, '>', A(PAL_ACCENT, PAL_BG));
    int start = a->edit.cur >= width ? a->edit.cur - width + 1 : 0;
    for (int i = 0; i < width && start + i <= a->edit.len; i++) {
        int pos = start + i;
        put(f, 2 + i, row, pos < a->edit.len ? (uint8_t)a->edit.buf[pos] : ' ',
            pos == a->edit.cur ? A(PAL_INK, PAL_ACCENT) : A(PAL_FG, PAL_BG));
        if (pos == a->edit.cur) f->bg_full[row][2 + i] = 0;
    }
    kbd_draw(&a->kbd, f, TC_KBD_ROW);
}

static void draw_detail(agents_client *a, deck_frame *f)
{
    ui_text(f, 1, 1, "DETAIL", B(PAL_ACCENT, PAL_BG));
    hline(f, 2, A(PAL_BORDER, PAL_BG));
    if (!a->detail_ready) {
        ui_text(f, 1, 3, "loading\xa3", A(PAL_DIM, PAL_BG));
        return;
    }
    ui_blit_screen(f, &a->detail, 3, DECK_GRID_ROWS - 4);
}

void ac_compose(agents_client *a, deck_frame *f, ui_status *st)
{
    ui_clear(f);
    st->tab = TAB_AGENTS;
    ui_status_bar(f, st);
    const char *hints = "\x87OPEN \x88" "DETAILS \x89" "CMD R:TERM \x83MENU";
    switch (a->view) {
    case AC_DETAIL:
        draw_detail(a, f);
        hints = "\x83 BACK";
        break;
    case AC_APPROVAL:
        draw_list(a, f);
        draw_dialog(a, f);
        hints = "\x87" "APPROVE \x83" "DENY \x88VIEW \x89NOTE START:SNOOZE SEL:NEXT";
        break;
    case AC_NOTE:
        draw_list(a, f);
        draw_dialog(a, f);
        draw_editor(a, f);
        hints = "\x87KEY \x89" "BKSP START:DONE \x83" "CANCEL";
        break;
    case AC_COMMAND:
        draw_list(a, f);
        draw_editor(a, f);
        hints = "\x87KEY \x89" "BKSP START:SEND \x83" "CANCEL";
        break;
    default:
        draw_list(a, f);
        break;
    }
    /* Notice line just above the hint bar (except while typing). */
    if (a->view != AC_NOTE && a->view != AC_COMMAND && a->notice[0] && plat_now_us() < a->notice_until) {
        uint8_t fg = a->notice_level == 2 ? PAL_ERR : a->notice_level == 1 ? PAL_WARN : PAL_ACCENT;
        ui_fill(f, 0, DECK_GRID_ROWS - 2, DECK_GRID_COLS, A(fg, PAL_BG));
        ui_text(f, 1, DECK_GRID_ROWS - 2, a->notice, A(fg, PAL_BG));
    }
    ui_hint_bar(f, hints, a->view == AC_LIST ? ac_badge(a) : NULL);
}
