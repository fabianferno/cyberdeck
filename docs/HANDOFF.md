# Handoff — state as of 2026-12-02 (fifth session)

Checkpoint for whoever picks this up next (human or agent: Claude Code, Antigravity, Grok Build). Read `AGENTS.md` first; this file only
covers what is not obvious from the code and the other docs.

## Where things are

Work is on **`main`** (fast-forwarded from `m1-protocol`; both point at the same commit). No PR.

| Milestone | State |
|---|---|
| M1 protocol + crypto in Go | Done. |
| M2 hub skeleton + deckcli | Done. |
| M3 PSP net bench | **Code done, not yet run on the PSP.** No numbers yet. |
| M4 Monocypher on PSP | **Host side done.** `proto.c` does the handshake + AEAD; the self-test passes every vector on the host and the C client runs the bench against the real hub. Not yet run on the PSP or in PPSSPP. |
| M5 grid renderer | **Logic done**: font atlas, renderer, status/hint bars, SCREEN_FULL/DIFF apply. Verified on the host (pixel checks + screenshot); the VRAM path in `main.c` is untested on hardware. |
| M6 shell channel | **Hub side done** (PTY + vt10x + diff streaming + audit log; `deckcli term`). **PSP side done on the host**: `termclient.c` drives a real bash on the hub through the on-screen keyboard in `make test`. The PSP loop in `main.c` is untested on hardware. |
| M7 agents | **Done except a real adapter.** Adapter interface + manager + **demo adapter** on the hub (`demo_agents = true`); AGENTS channel; PSP AGENTS tab with the approval dialog (hold ✕ 1 s for prod, note, deny, snooze, view), detail view and commands; `deckcli agents`. The C tab is driven against the hub in `make test`. There is no real adapter: the user runs no agents yet (asked 2026-11-30). "QM on Fly.io" in the original spec was not one of theirs and has been removed. |
| M8 resilience | **Session resume done** (hub keeps the shell for `session_ttl`, PSP reconnects with backoff and RESUMEs; tested with the C client dropping its socket mid-session). **Macros (△) done** (hub.toml `[[macro]]` → `MACROS` → TERM menu; the C client runs one against the hub in `make test`). Snooze is the approval snooze (START in the dialog, M7). Command history (L) was done in M6. |

`make test` runs everything that can run without a PSP. `make psp` builds `psp/EBOOT.PBP` (Docker,
`pspdev/pspdev`); it builds cleanly as of this commit, with `-Wall -Wextra -Werror`.

## Next step: one session on the PSP

`docs/PSP_SETUP.md` → "Test session" is the whole procedure (hub + benchhub on the Mac, copy
`EBOOT.PBP` + `deck.key` + `deck.cfg`, then self-test → □ plaintext bench → △ encrypted bench → ✕
TERM). Bring back: the self-test line and crypto timings, both `bench.txt` blocks, and how TERM
feels (RTT/K/s in the status bar while output scrolls).

In the same session: the AGENTS tab with the demo agents (PSP_SETUP step 3): does hold-✕ feel
right, is the dialog readable on the real screen?

Then, in order:

1. Set `term_fps` (hub.toml) and, if needed, the bench chunk sizes from the numbers. AGENTS.md says
   to stop and report after M3: the numbers are what the frame rate depends on.
2. If the self-test fails on device: the vectors and the Monocypher build are the suspects, not
   the protocol (it passes byte-for-byte on x86-64 with gcc and clang).
3. If TERM drawing is slow: it already draws through cached VRAM with one
   `sceKernelDcacheWritebackAll` per frame; next step would be sceGu with a font texture.
4. Try a drop: run `top`, switch WLAN off for a few seconds, switch it back: the same shell should
   come back ("link back: same shell").

Things on the PSP that only hardware can confirm: Wi-Fi bring-up, `select()`-based timeouts (pspdev's
libcglue maps `select` to `sceNetInetSelect`), drawing to VRAM at `sceGeEdramGetAddr() | 0x40000000`
after `pspDebugScreenInit`, `sceRtcGetCurrentClockLocalTime` (new `-lpsprtc` link, passes
fixup-imports), d-pad auto-repeat timings (400 ms, then 70 ms), non-blocking `connect()` with
`fcntl(O_NONBLOCK)` (pspdev's libcglue maps it to a socket option), drawing via cached VRAM
(`0x04000000`) shown through the uncached mapping, the auto-reconnect loop.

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
