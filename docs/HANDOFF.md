# Handoff — state as of 2026-12-03 (fifth session, first on the device)

Checkpoint for whoever picks this up next (human or agent: Claude Code, Antigravity, Grok Build). Read `AGENTS.md` first; this file only
covers what is not obvious from the code and the other docs.

## Where things are

Work is on **`main`** (fast-forwarded from `m1-protocol`; both point at the same commit). No PR.

| Milestone | State |
|---|---|
| M1 protocol + crypto in Go | Done. |
| M2 hub skeleton + deckcli | Done. |
| M3 PSP net bench | **Done on the PSP** (2026-12-03); numbers below. |
| M4 Monocypher on PSP | **Done on the PSP**: self-test passes every vector on the device; encrypted bench runs against the hub. |
| M5 grid renderer | **Logic done**: font atlas, renderer, status/hint bars, SCREEN_FULL/DIFF apply. Verified on the host (pixel checks + screenshot); the VRAM path in `main.c` is untested on hardware. |
| M6 shell channel | **Hub side done** (PTY + vt10x + diff streaming + audit log; `deckcli term`). **PSP side done on the host**: `termclient.c` drives a real bash on the hub through the on-screen keyboard in `make test`. The PSP loop in `main.c` is untested on hardware. |
| M7 agents | **Done except a real adapter.** Adapter interface + manager + **demo adapter** on the hub (`demo_agents = true`); AGENTS channel; PSP AGENTS tab with the approval dialog (hold ✕ 1 s for prod, note, deny, snooze, view), detail view and commands; `deckcli agents`. The C tab is driven against the hub in `make test`. There is no real adapter: the user runs no agents yet (asked 2026-11-30). "QM on Fly.io" in the original spec was not one of theirs and has been removed. |
| M8 resilience | **Session resume done** (hub keeps the shell for `session_ttl`, PSP reconnects with backoff and RESUMEs; tested with the C client dropping its socket mid-session). **Macros (△) done** (hub.toml `[[macro]]` → `MACROS` → TERM menu; the C client runs one against the hub in `make test`). Snooze is the approval snooze (START in the dialog, M7). Command history (L) was done in M6. |

`make test` runs everything that can run without a PSP. `make psp` builds `psp/EBOOT.PBP` (Docker,
`pspdev/pspdev`); it builds cleanly as of this commit, with `-Wall -Wextra -Werror`.

## First device session (2026-12-03, PSP-3000 on venue Wi-Fi, hub on the Mac)

Verified on hardware: the self-test (every vector passes on the PSP's MIPS CPU), Wi-Fi bring-up,
both benches, the encrypted handshake, TERM (a real shell, `ls`, TAB completion via R), drawing to
VRAM. Bench (`bench.txt`, same LAN):

| | RTT avg (min–max) | best KB/s (chunk) | 4096-byte chunks |
|---|---|---|---|
| plaintext | 18.2 ms (8.6–59.1) | 350 (1024) | 165 KB/s |
| encrypted | 15.0 ms (9.1–39.5) | 377 (1400) | 61 KB/s |

Crypto on the PSP: X25519 keygen 10.9 ms, handshake math 11.4 ms, AEAD 6.5 MB/s (0.6 ms per 4 KB
frame): crypto is not a bottleneck. Frames over ~2 KB are slow (4 KB chunks collapse, probably the
PSP's small TCP receive window); a 60×26 SCREEN_FULL is ~3.1 KB but rare, and diffs are small.
`term_fps` default raised from 10 to 20 (one frame in flight, so a slower link throttles itself).

Found on the device and fixed this session (the fixes are built but **not yet re-tested on the PSP**):

- **Empty profile slot**: `sceNetApctlConnect(1)` failed with 0x80110601 (BAD_NETCONF) after the
  user deleted and re-added the connection: slots are not renumbered while the XMB lists it first.
  The PSP now falls back to the first slot that holds a connection and prints its name.
- **No reconnect after WLAN off/on**: the PSP only noticed a dead link through a socket error,
  which never comes when Wi-Fi goes away. It now treats WLAN off / no IP (checked every 0.5 s) or
  15 s without a frame as a lost link, then reconnects and RESUMEs.
- **No approvals in the demo**: unanswered demo approvals expire after 30 min in the manager, but
  the demo adapter kept them as pending and never raised a new round. It now drops them.
  SELECT on the AGENTS list with nothing waiting says "no approvals waiting".
- **Font too bold**: font8x8 has 2-pixel strokes; `mkfont.py` now thins every horizontal run of 2+
  pixels by one (bold text is still drawn by smearing one pixel right, so it now differs from
  normal text). **Keyboard too wide**: keys are 4 cells (block of 3 + gap), 40 columns, centred.

Second round on the device (same day): approvals (hold ✕ on prod, ○ deny) and TERM (`ls`,
`clear`, `top`) **work**. The first liveness fix dropped the link on every frame (`now - last_rx`
with `last_rx` stamped after `now`: unsigned wrap); fixed with a fresh clock. WLAN off/on then
left the PSP stuck "retrying": `wifi_poll` only called `sceNetApctlConnect` when the state read
exactly DISCONNECTED, and only on the hub-connect backoff (up to 10 s). Now Wi-Fi is polled every
0.5 s, a join is (re)started when none is running, when DISCONNECTED 3 s after starting, or after
20 s stalled (with `sceNetApctlDisconnect` first), the hub is tried as soon as Wi-Fi is back, and
the hint bar names the stage. The analog stick now drives the d-pad.

Third round: **verified on the device**. With `top` running, WLAN off then on: the PSP dropped
the link itself, rejoined Wi-Fi (with a new DHCP address), reconnected and RESUMEd the same shell
9 s after the drop ("link back: same shell"); the audit log shows `session.resume` of the session
`top` was started in. The analog stick works.

Still to check on the device: the macros menu (△ in TERM), raw mode (SELECT) with `vim`, how the
thinner font and the narrower keyboard read on the real screen.

Things on the PSP that only hardware can confirm: `select()`-based timeouts (pspdev's libcglue maps
`select` to `sceNetInetSelect`), `sceRtcGetCurrentClockLocalTime`, d-pad auto-repeat timings
(400 ms, then 70 ms), non-blocking `connect()` with `fcntl(O_NONBLOCK)`, the auto-reconnect loop.
The user's PSP clock was set to 2011 (deck.seed's file date): only the status-bar clock cares.

## Decisions made beyond the original spec

All are in `docs/PROTOCOL.md` / `docs/UI.md`; listed here so they are not mistaken for givens.

From the first session:

- Several messages are packed into one encrypted frame: `type u8 | chan u8 | plen u16 | payload`.
- RESUME is an encrypted message (type 0x04, first frame), not plaintext inside CONFIRM.
- OPEN carries only the kind; the channel is in the header.
- Diff runs: `row | col | n | cells`, RLE as `n|0x80` + one cell, terminator `0xFF`, never cross a row.
- Attr byte: fg bits 0–3, bg bits 4–6, bold bit 7, so only palette 0–7 can be a background.
- Both sides reject an all-zero X25519 result.
- KV limits (key 12, value 44, 4 lines) and the 32-agent cap were invented; revisit for M7.
- The real hub has no plaintext mode. `tools/benchhub` is a separate dev-only binary.

New this session:

- **ACK = "the seq I now hold".** A PSP that drops a diff (wrong base) ACKs its old seq; the hub sees
  a seq it did not just send and sends SCREEN_FULL. Seq 0 is never a frame. No new message type.
- **INPUT_KEY codes** defined (printable ASCII as itself; TAB/ENTER/ESC/BKSP as their ASCII; arrows
  etc. 0x80–0x89; mods CTRL/ALT/SHIFT bits). INPUT_LINE is written followed by CR.
- **TERM grid is 60×26** (`term_rows`), rows 27–32 local (label, line editor, keyboard). One shell
  per connection; the shell dies with the connection until RESUME exists (M8).
- **Glyph table extended** beyond UI.md with ├┤┬┴┼░▒▓·… (0x9A–0xA3) for terminal output; heavy and
  double box characters map onto the light ones. Font and hub table are generated together by
  `tools/font/mkfont.py`.
- **Keyboard layers**: abc → ABC → 123 → #+= (UI.md only had "123"). Uppercase needed a layer.
- **Line-mode TAB / R**: sends the typed text as INPUT_KEYs, then TAB, and clears the local line, so
  the shell's completion works without a new message type.
- **PSP menu**: ✕ TERM, △ encrypted bench, □ plaintext bench, SELECT self-test. `deck.cfg`: `port`
  is the hub (default 7878), `bench_port` the benchhub. The user's old M3 `deck.cfg` (port=7879)
  must be updated — PSP_SETUP says so.
- **Audit log** (`audit_log`, default `audit.log` next to hub.toml, JSON lines, 0600). Every TERM
  open/close/line/key is recorded *before* it is acted on; if the write fails the input is refused.
  Raw keys are logged one per line (verbose but complete).
- **VT library: `hinshun/vt10x`** (pinned pseudo-version, zero dependencies; alt screen, app cursor
  mode, DEC line drawing). `charmbracelet/x/vt` was the alternative: more active, but 15 transitive
  modules and only a v0.1.0 tag. vt10x's mode bits are unexported; `TestGlyphModeBits` guards the
  values copied into `hub/term/cells.go`.
- **PSP randomness**: no user-mode CSPRNG, so `rng.c` pools BLAKE2b over timer jitter, MAC, clock,
  a `deck.seed` file, Wi-Fi/button/network timing. Session keys stay fresh even if this pool were
  weak (the hub's ephemeral key and nonce are random); what the pool protects is forward secrecy.
- **Client timeouts**: 5 s for TCP connect and for WELCOME, 15 s idle on reads; PING after 5 s
  without sending.
- **Sessions** (third session): new message `SESSION` (0x05, S→C, id + resumed flag). The hub sends
  it when the first TERM creates a session and in answer to RESUME; unknown/expired ids get a new
  session and the PSP opens a fresh shell. A RESUME for a session still attached to another
  connection takes it over and closes the old connection. Leaving TERM with ○ while the link is
  *up* sends CLOSE (hangs the shell up); leaving while it is *down* keeps the shell for
  `session_ttl`.
- **AGENTS channel** (fourth session): new message `APPROVAL_DONE` (0x46: id + outcome) so the PSP's
  queue follows the hub (decided elsewhere, expired, snoozed, withdrawn). The channel syncs the
  latest state at most 4×/s instead of replaying events (constraint 3). DETAIL_REQ is answered with
  a word-wrapped SCREEN_FULL (seq 0, not ACKed) on the agents channel; no scrolling yet (30 rows).
  The adapter interface differs from the SPEC sketch: adapters push through a `Sink` (Agent,
  Approve, Withdraw) with their own string keys, and the manager assigns the u8/u16 wire IDs.
  AGENTS replaced the UI.md right-hand panel with a bottom panel (no room in 60 columns). The PSP
  holds up to 8 approvals; more stay on the hub and arrive after a reconnect. Snooze is 10 min.
- **Deck navigation**: the menu's ✕ opens AGENTS (home); R/L go to TERM; ○ with the keyboard
  hidden returns to AGENTS; ○ in AGENTS returns to the menu without hanging up the shell (it is
  resumed next time). TERM is opened on its first visit, not at connect. After `exit`, START opens
  a new shell in the same session. The keepalive PING runs whatever the tab.
- **Agent instructions** (third session): `AGENTS.md` is the single source (Antigravity reads it
  directly). `CLAUDE.md` imports it with `@AGENTS.md` and also says in plain words to read it.
  Grok Build's docs (docs.x.ai/build) did not document AGENTS.md or a GROK.md; they mention a
  default-on scanner for `CLAUDE.md`, so Grok should reach AGENTS.md through that pointer. Not
  verified with Grok itself.

New in the fifth session:

- **Resume ordering fix.** The hub woke the resumed shell's streamer before sending SESSION, so a
  SCREEN_FULL could arrive first (TestTermSurvivesReconnectWithResume failed every run on macOS).
  Resume is now claim (stop the expiry) → send SESSION → attach.
- **Macros** (new message `MACROS` 0x32, S→C): the hub holds them in hub.toml (`[[macro]]`, ≤12,
  label ≤16, text ≤120, printable ASCII) and sends them once after OPEN(TERM); not on RESUME.
  The PSP's △ menu inserts the text into the line editor and never sends ENTER: a macro runs as an
  ordinary, audited INPUT_LINE when the user presses START. Kept on the hub (not a file on the
  Memory Stick) because the commands belong to the server and change without USB.
  `[[macro]]` must come last in hub.toml (TOML: later keys belong to the table);
  `TestExampleConfigLoads` guards the example. `deckcli term` ignores MACROS.

## Environment notes

- PSP: PSP-3000, firmware 6.61, ARK-4 as a *live* CFW — run ARK Loader again after every full power-off.
- Go 1.25. `golang.org/x/crypto` pinned to v0.48.0 and `golang.org/x/term` to v0.40.0: newer
  releases need Go 1.26.
- The user's Mac has `GOSUMDB=off` globally; use `GOSUMDB=sum.golang.org` when changing dependencies.
- PSP link step: `LIBS = -lpsppower -lpspwlan -lpsprtc`. Don't list libraries that `build.mak`
  already adds ("could not fixup imports, stubs out of order").
- `deck.cfg` comments must be on their own line. `deck.key` is 32 raw bytes, same file on both ends,
  git-ignored (`hub genkey` creates it).
- PPSSPP is not installed on the Mac. A headless PPSSPP build in the cloud session was not allowed,
  so the EBOOT has only been compiled, never executed.
- `make test` needs bash for the TAB-completion test (skipped if missing) and writes
  `build/term.ppm` / `build/preview.ppm` (screens rendered by the PSP code on the host).
- In a Linux container, Docker may need `dockerd` started by hand before `make psp`.

## Still open (ask the user)

- Nothing for M7 until the user has a real agent. When they do: a real adapter implements
  `agents.Adapter` (hub/agents/agents.go) like `demo.go` does, and gets a hub.toml section.
- EC2 region, OS and port. Do not deploy or touch security groups without asking.
- Confirm Grok Build picks up the instructions (open the repo in `grok` and ask what the hard
  constraints are). If not, a `GROK.md` copy or symlink of AGENTS.md is the fallback.
