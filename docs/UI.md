# UI

Mockups (drawn at 2× for readability): https://claude.ai/artifact/2D6xKTycJdPoV27aPiLZz4
Screens: Agents (home), Approval prompt, Terminal + d-pad keyboard.

## Grid

The real screen is 480×272. All UI is a **60×34 grid of 8×8 cells**, one font, no proportional
text. The mockups are a visual reference; the grid is the source of truth.

```
row 0        status bar  : ◆ DECK | tabs (L/R) | path | E2E 84ms WIFI BAT 03:04
rows 1–32    content     : per tab
row 33       hint bar    : ✕ OPEN  △ DETAILS  □ COMMAND  ○ BACK      [1 NEEDS YOU · SELECT]
```

The status bar and hint bar are drawn **locally on the PSP** (they show local state such as battery, RTT and
the current tab). The content area comes from the hub as cells (TERM/LOGS/CHAT/detail views) or is drawn
locally from compact messages (AGENTS list, APPROVAL dialog).

## Palette (16 entries, attr fg/bg index)

| # | Name | Hex | Use |
|---|---|---|---|
| 0 | bg | #070A09 | background |
| 1 | fg | #CFEFDF | body text |
| 2 | dim | #8FA89B | secondary text |
| 3 | faint | #6F8F7F | labels, timestamps |
| 4 | accent | #7CFFB2 | phosphor green: selection, RUN, active tab (themeable: amber #FFB547, cyan #6FE3FF, pink #F48FD8) |
| 5 | warn | #FFB547 | WAIT / approvals |
| 6 | err | #FF7A7A | FAIL / ○ |
| 7 | sel_bg | #0F1D17 | selected row |
| 8 | warn_bg | #1F1808 | row needing approval |
| 9 | border | #1E2C26 | separators |
| 10 | btn_x | #6CA8FF | ✕ |
| 11 | btn_tri | #3DDC97 | △ |
| 12 | btn_sq | #F48FD8 | □ |
| 13 | ink | #070A09 | text on accent/warn fills |
| 14 | warn_text | #FFE2B0 | approval title |
| 15 | warn_label | #B79A66 | approval labels |

Optional: faint 1-px scanline overlay every 2 px (cheap with sceGu; skip if it costs frame time).

## Custom glyphs (font atlas 0x80+)

`◆ ▶ ● ○ ! × ✓ ✕ △ □ ▂ ▄ ▆ Δ ↑ ↓ ← → ─ │ ┌ ┐ └ ┘ ▌ █`. The state symbol always accompanies the color
(●RUN, !WAIT, ×FAIL, ✓DONE, ○IDLE), so states read on a washed-out screen.

## Tabs (L/R to switch)

1. **AGENTS (home).** Left: list (name ≤14, state, summary ≤40). Right: details for the selected agent
   (host, uptime, task, 3 most recent events). Rows needing approval use warn_bg. Footer badge "N NEEDS YOU ·
   SELECT" jumps to the oldest pending approval.
2. **TERM.** Shell on the hub. Line editor row above the keyboard with local echo and a "LINE MODE · LOCAL
   ECHO" label. The status bar shows `Δ cells`, `KB/s` and `RTT` (keep these; they're the honesty meter).
3. **CHAT.** LLM channel; hub word-wraps to 60 cols and streams word chunks.
4. **LOGS.** Summary line per source; ✕ drills into the full tail (diff-rendered).

## Approval dialog

A centered box with a warn border and a header "! APPROVAL NEEDED · <agent> · <age>". It contains the title (≤48),
up to 4 KV lines (CHANGES / WHY / ROLLBACK), and three actions:
**✕ APPROVE · ○ DENY · △ VIEW (detail)**. □ = reply to agent with a note. START = snooze 10 min.
If `prod=1`, the footer shows "HOLD ✕ 1s TO CONFIRM PROD" and approve requires a 1 s hold with a
progress fill.

## Controls

| Button | AGENTS | TERM (keyboard up) | Approval |
|---|---|---|---|
| D-pad | move selection | move key | — |
| ✕ | open agent | type key | approve (hold if prod) |
| ○ | back | hide keyboard | deny |
| △ | details | macros menu | view detail |
| □ | command prompt | backspace | reply with note |
| L / R | prev/next tab | history / tab-complete | — |
| SELECT | jump to approval | toggle raw mode | — |
| START | menu | send line (ENTER) | snooze |

Keyboard layout (10 columns): `qwertyuiop / asdfghjkl- / zxcvbnm|/. / TAB ESC ^C ↑ SPACE(3) 123 ENTER(2)`.
`123` toggles a symbols layer.
