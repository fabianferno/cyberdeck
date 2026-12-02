/* TERM tab client (M6, PSP side): applies the hub's frames to a deck_screen
 * and ACKs them, turns button presses into line-mode editing or raw keys,
 * keeps the link alive, and composes the 60x34 frame (docs/UI.md).
 * Portable C99: the host test drives it against the real hub. */
#ifndef DECK_TERMCLIENT_H
#define DECK_TERMCLIENT_H

#include <stdint.h>

#include "kbd.h"
#include "lineedit.h"
#include "proto.h"
#include "render.h"
#include "screen.h"
#include "ui.h"

/* Buttons, independent of the PSP SDK's bit values. */
enum {
    BTN_UP = 1 << 0, BTN_DOWN = 1 << 1, BTN_LEFT = 1 << 2, BTN_RIGHT = 1 << 3,
    BTN_CROSS = 1 << 4, BTN_CIRCLE = 1 << 5, BTN_TRIANGLE = 1 << 6, BTN_SQUARE = 1 << 7,
    BTN_L = 1 << 8, BTN_R = 1 << 9, BTN_START = 1 << 10, BTN_SELECT = 1 << 11,
};

#define TC_VIEW_ROWS 26   /* hub rows shown: content rows 1-26 */
#define TC_LABEL_ROW 27
#define TC_EDIT_ROW 28
#define TC_KBD_ROW 29     /* rows 29-32 */
#define TC_MENU_ROWS 4    /* macros menu: 3 columns x 4 rows in the keyboard's place */
#define TC_MENU_COL_W 20
#define TC_PING_IDLE_US (5u * 1000u * 1000u) /* PROTOCOL.md §5 */

enum { TC_OPENING, TC_OPEN, TC_CLOSED };
enum { TC_OK = 0, TC_LEAVE = 1, TC_ERROR = -1 };

typedef struct {
    deck_link *link;
    uint8_t chan;
    int state;
    deck_screen scr;
    deck_line line;
    deck_kbd kbd;
    int kbd_visible;
    int raw;
    char notice[64];
    uint64_t notice_until;
    /* link meter */
    int rtt_ms;
    uint32_t ping_stamp;
    uint64_t ping_sent_at, last_tx;
    int ping_outstanding;
    uint32_t window_bytes, kbps10;
    uint64_t window_start;
    uint32_t frames;
    /* session (PROTOCOL.md "Sessions") */
    uint8_t session_id[16];
    int have_session;
    int resuming; /* RESUME sent, SESSION not yet received */
    uint32_t resumes;
    const char *badge; /* hint-bar badge set by the app (approvals waiting), may be NULL */
    /* macros menu (△): entries from the hub's MACROS message */
    deck_macro macros[DECK_MAX_MACROS];
    int n_macros;
    int menu;     /* menu open */
    int menu_sel;
} term_client;

void tc_init(term_client *t, deck_link *link, uint8_t chan);

/* Sends OPEN(TERM). */
int tc_open(term_client *t);

/* After a dropped link: the caller has made a new encrypted connection on
 * the same deck_link. Sends RESUME (or OPEN if the hub never gave a session
 * id). Screen, line and keyboard state are kept; the hub answers with a
 * SCREEN_FULL, or with a new session in which a fresh shell is opened. */
int tc_resume(term_client *t);

/* Handles one received frame (plaintext of n bytes, wire size wire_n).
 * TC_ERROR on a protocol error (the caller drops the connection). */
int tc_on_frame(term_client *t, const uint8_t *plain, size_t n, size_t wire_n);

/* Handles newly pressed buttons (BTN_*). TC_LEAVE when the user asked to
 * leave TERM, TC_ERROR if sending failed. */
int tc_on_buttons(term_client *t, unsigned pressed);

/* Periodic work: keepalive PING, throughput window. Call often. */
int tc_tick(term_client *t);

/* Composes the whole frame. st supplies the parts only the platform knows
 * (Wi-Fi, battery, clock, link state); the TERM fields are filled in here. */
void tc_compose(term_client *t, deck_frame *f, ui_status *st);

/* Shows a notice in the label row (e.g. from the AGENTS channel). */
void tc_notice(term_client *t, const char *text);

/* Helpers used by tests and macros. */
int tc_type_text(term_client *t, const char *s);
int tc_enter(term_client *t);

#endif
