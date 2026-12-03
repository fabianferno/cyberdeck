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

Codes, in that order from 0x80: ◆80 ▶81 ●82 ○83 !84 ×85 ✓86 ✕87 △88 □89 ▂8A ▄8B ▆8C Δ8D ↑8E ↓8F
←90 →91 ─92 │93 ┌94 ┐95 └96 ┘97 ▌98 █99. Added for terminal output (tree, htop, vim splits):
├9A ┤9B ┬9C ┴9D ┼9E ░9F ▒A0 ▓A1 ·A2 …A3. The hub maps heavy/double/rounded box variants onto the
light ones and a few typographic characters (curly quotes, dashes) onto ASCII; anything else
becomes `?`. ASCII comes from font8x8 (public domain). The font (`psp/src/font.c`) and the hub's
mapping (`hub/proto/glyphs_gen.go`) are generated together by `tools/font/mkfont.py`; edit the
glyph art there.

## Tabs (L/R to switch)

1. **AGENTS (home).** Rows 3–19: the list, one agent per row (marker, state glyph, name ≤14, state
   word, summary cut to 36), scrolling past 17 agents; rows needing approval use warn_bg. Rows 21–28:
   the selected agent (state, full summary, its waiting approvals with their age). Host, uptime and
   recent events are behind △ (DETAIL_REQ), not on this screen: 60 columns cannot hold a list and a
   right-hand panel. Row 32: the latest notice. Footer badge "N NEEDS YOU · SELECT" jumps to the
   oldest pending approval.

   ![AGENTS tab](img/psp-agents.png)
2. **TERM.** Shell on the hub. Rows 1–26 are the hub's 60×26 terminal grid; rows 27–32 are local:
   a label row, the line editor row with local echo ("LINE MODE · LOCAL ECHO"), and the 4-row
   keyboard. The status bar shows `Δ cells`, `KB/s` and `RTT` (keep these; they're the honesty meter).
3. **CHAT.** LLM channel; hub word-wraps to 60 cols and streams word chunks.
4. **LOGS.** Summary line per source; ✕ drills into the full tail (diff-rendered).

## Approval dialog

A centered box with a warn border and a header "! APPROVAL NEEDED · <agent> · <age>". It contains the title (≤48),
up to 4 KV lines (CHANGES / WHY / ROLLBACK), and three actions:
**✕ APPROVE · ○ DENY · △ VIEW (detail)**. □ = reply to agent with a note. START = snooze 10 min.
If `prod=1`, the footer shows "HOLD ✕ 1s TO CONFIRM PROD" and approve requires a 1 s hold with a
progress fill; releasing early sends nothing. □ opens the keyboard for a note (START: done, ○:
cancel); the note goes with the next decision. SELECT shows the next waiting approval. The box
spans columns 1–58 so a 44-character value fits beside its key.

![Approval dialog, mid-hold](img/psp-approval.png)

## Controls

| Button | AGENTS | TERM (keyboard up) | Approval |
|---|---|---|---|
| D-pad | move selection | move key | — |
| ✕ | open agent | type key | approve (hold if prod) |
| ○ | back | hide keyboard | deny |
| △ | details | macros menu | view detail |
| □ | command prompt | backspace | reply with note |
| L / R | prev/next tab | history / tab-complete | — |
| ○ (keyboard hidden) | — | back to AGENTS | — |
| SELECT | jump to approval | toggle raw mode | — |
| START | menu | send line (ENTER) | snooze |

The analog stick works as the d-pad everywhere (dominant axis only, wide dead zone, same
auto-repeat when held).

Keyboard layout (10 columns): `qwertyuiop / asdfghjkl- / zxcvbnm|/. / TAB ESC ^C ↑ SPACE(3) 123 ENTER(2)`.
The layer key cycles abc → ABC (`QWERTYUIOP / ASDFGHJKL_ / ZXCVBNM,;:`) → 123 (`1234567890 /
!@#$%^&*() / -_=+[]{};:`) → #+= (`'"`~<>?\|/ / ,.;:!$&*() / []{}#%^@=+`) → abc; its label names the
next layer.

TERM with the keyboard hidden (○): the d-pad edits the line (↑↓ history, ←→ cursor) or, in raw
mode, sends arrow keys; ✕ brings the keyboard back; ○ leaves TERM. In raw mode L/R send ←/→. In
line mode R is TAB-complete: the typed text goes to the shell as keys, then TAB, and the local
line starts empty again (whatever is typed next is appended on ENTER).

**Macros (△ in TERM, keyboard shown or hidden).** The menu replaces the keyboard rows 29–32: up to
12 hub-defined entries (`[[macro]]` in hub.toml, sent in `MACROS`) in 3 columns × 4 rows, filled
column by column; the label row shows the selected entry's full command. D-pad picks (→ from a row
the next column lacks lands on that column's last entry), ✕ puts the command into the line editor
at the cursor (raw mode: sends it as keys) and closes the menu; it never presses ENTER, so START
runs it after a look. △ or ○ closes the menu. With no macros the menu says how to add them.

![TERM as rendered by the PSP code on the host](img/psp-term.png)
