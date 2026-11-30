/* AGENTS tab (M7, PSP side; docs/UI.md): the agent list, the approval
 * dialog (✕ approve, hold 1 s for prod; ○ deny; △ view; □ note; START
 * snooze), agent details and commands. Applies AGENT_LIST / AGENT_UPDATE /
 * APPROVAL_REQ / APPROVAL_DONE / NOTIFY and the DETAIL_REQ answer.
 * Portable C99, fixed buffers; the host test drives it against the hub. */
#ifndef DECK_AGENTSCLIENT_H
#define DECK_AGENTSCLIENT_H

#include <stdint.h>

#include "kbd.h"
#include "lineedit.h"
#include "proto.h"
#include "render.h"
#include "screen.h"
#include "ui.h"

#define AC_MAX_QUEUE 8           /* approvals held; more wait on the hub */
#define AC_HOLD_US 1000000u      /* prod approvals: hold ✕ this long */
#define AC_LIST_ROW 3            /* first agent row */
#define AC_LIST_ROWS 17          /* rows 3-19 */

enum { AC_LIST, AC_APPROVAL, AC_NOTE, AC_COMMAND, AC_DETAIL };
enum { AC_OK = 0, AC_TO_TERM = 1, AC_LEAVE = 2, AC_ERROR = -1 };

typedef struct {
    deck_approval a;
    uint64_t received; /* for the age shown in the dialog */
} ac_pending;

typedef struct {
    deck_link *link;
    uint8_t chan;
    int open; /* AGENT_LIST received */

    deck_agent agents[DECK_MAX_AGENTS];
    int n_agents;
    ac_pending queue[AC_MAX_QUEUE]; /* oldest first */
    int n_queue;

    int view, back_view; /* back_view: where ○ returns from DETAIL */
    int sel, top;        /* selected agent, first visible row */
    uint16_t shown;      /* approval in the dialog */
    int holding;
    uint64_t hold_start;
    char note[DECK_MAX_NOTE + 1];

    deck_line edit;
    deck_kbd kbd;
    deck_screen detail;
    int detail_ready;

    char notice[DECK_MAX_NOTIFY + 1];
    uint8_t notice_level;
    uint64_t notice_until;
    uint32_t notice_seq; /* increments with every new notice */
    char badge[32];
} agents_client;

void ac_init(agents_client *a, deck_link *link, uint8_t chan);

/* Sends OPEN(AGENTS). Also after a reconnect: the hub resends everything,
 * so local state is cleared first. */
int ac_open(agents_client *a);

/* Handles one received frame; AC_ERROR on a malformed message. */
int ac_on_frame(agents_client *a, const uint8_t *plain, size_t n);

/* Call every frame with newly pressed and currently held buttons (BTN_*
 * from termclient.h). Returns AC_TO_TERM, AC_LEAVE, AC_ERROR or AC_OK. */
int ac_on_buttons(agents_client *a, unsigned pressed, unsigned held);

void ac_compose(agents_client *a, deck_frame *f, ui_status *st);

/* "N NEEDS YOU · SELECT" while approvals wait, else NULL. Points into a. */
const char *ac_badge(agents_client *a);

#endif
