# AGENTS.md — psp-deck

Instructions for any coding agent working in this repo (Claude Code, Google Antigravity, Grok
Build, …). This is the single source; `CLAUDE.md` only points here. Edit this file, not copies.

You are building a PSP cyberdeck: a PSP homebrew client (C) + a Go hub on EC2. Read `docs/SPEC.md`,
`docs/PROTOCOL.md` and `docs/UI.md` before writing code. `docs/HANDOFF.md` has the current status,
what is verified and what is not, and the decisions made so far: read it before starting work, and
update it before you stop.

## Hard constraints (do not violate)

1. **The PSP is a dumb terminal.** No JSON, HTML, TLS, images or terminal-escape parsing on the PSP.
   The hub does all of that and sends grid cells / compact binary messages.
2. **Bandwidth and latency are scarce.** PSP Wi-Fi is 802.11b, and real throughput and RTT are poor. Every
   message must be justified in bytes. Never stream raw output; send screen diffs (see PROTOCOL.md).
3. **Backpressure, not buffering.** At most one screen frame in flight. If the PSP is behind, the hub
   drops intermediate frames and sends only the latest state.
4. **Security is non-negotiable.** The hub exposes a shell on the public internet. All traffic after
   the handshake is authenticated-encrypted. No plaintext debug mode on the public port. Any crypto
   change must keep the Go and C implementations passing the shared `test-vectors/`.
5. **PSP memory/CPU:** 32 MB RAM on PSP-1000 (64 MB on later models, but target 32 MB), 333 MHz MIPS. No dynamic
   allocation in the render/net hot loop. Fixed-size buffers.

## Stack

- **PSP:** C99, PSPSDK via the pspdev toolchain (https://github.com/pspdev/pspdev — the
  `pspdev/pspdev` Docker image is the easiest route on macOS). Output `EBOOT.PBP`. Crypto: vendored
  **Monocypher 4.x** (single .c/.h). Rendering: sceGu (or direct framebuffer for the first milestone)
  with a custom 8×8 bitmap font atlas.
- **Hub:** Go. `golang.org/x/crypto` (curve25519, blake2b, chacha20poly1305 `NewX`). PTY via
  `github.com/creack/pty`. VT emulation via a Go VT library (e.g. `hinshun/vt10x` or
  `charmbracelet/x/vt` — evaluate and pick one).
- **Test client:** `tools/deckcli` in Go. It reuses the hub's protocol package and renders the grid in a
  terminal. It lets you develop most of the system without the PSP.
- **Emulator:** PPSSPP (macOS) with networking enabled, for fast iteration before real hardware.

## Build order (do these in order; each ends with something runnable)

1. **M1 – Protocol + crypto in Go.** `hub/proto` package: framing, handshake, message codecs.
   Generate `test-vectors/*.json` (keys, nonces, plaintext, ciphertext, transcript).
2. **M2 – Hub skeleton + deckcli.** Hub accepts connections, completes the handshake, and answers
   PING. deckcli connects from the Mac. Add a `bench` channel: hub streams N bytes; client reports RTT and
   throughput.
3. **M3 – PSP net bench app.** Connects to the Wi-Fi access point (net config dialog), opens TCP to the hub,
   runs the bench with crypto *disabled only against a local test hub*, and prints RTT and KB/s on screen.
   **Stop here and report the numbers.** They set the frame rate and chunk sizes.
4. **M4 – Monocypher on PSP.** Pass every test vector on device and in PPSSPP. Then run the bench over
   the encrypted link.
5. **M5 – Grid renderer.** 8×8 font atlas (ASCII + glyphs listed in UI.md), 60×34 grid, palette,
   SCREEN_FULL / SCREEN_DIFF apply. Status bar and hint bar.
6. **M6 – Shell channel.** Hub: PTY + VT emulator → cell grid → diff encoder at the agreed frame rate.
   PSP: line editor with local echo, d-pad keyboard, raw mode toggle (SELECT).
7. **M7 – Agents.** Hub adapter interface, a demo adapter, Agents tab, approval prompts,
   notifications. The user runs no real agents yet: do not build or ask about a real adapter until
   they name one.
8. **M8 – Resilience/polish.** Session resume after a Wi-Fi drop, macros (△), command history (L/R),
   snooze.

## Build and test

```sh
make doctor   # checks the toolchain and says how to fix what is missing
make test     # everything that runs without a PSP: Go tests (incl. the PSP's C clients built for
              # the host and driven against the real hub) + host builds of the portable PSP C
make psp      # psp/EBOOT.PBP via Docker (pspdev/pspdev image, linux/amd64)
make vectors  # regenerate test-vectors/ after an intended wire change
```

- `make test` must pass before every commit. Never skip or weaken a test to get green.
- Needs Go 1.25+, a C compiler (`cc`), bash, and Python 3 only for `tools/font/mkfont.py`.
  `golang.org/x/crypto` is pinned to v0.48.0 and `golang.org/x/term` to v0.40.0 (newer need Go 1.26);
  don't bump them casually.
- `make psp` needs a running Docker daemon. In a Linux sandbox without one, start `dockerd` first.
- No PSP or emulator is attached to agent sandboxes. Anything that only the device can confirm goes
  into `docs/HANDOFF.md` as unverified, and the user tests it with `docs/PSP_SETUP.md`.

## Conventions

- Keep the protocol in one place per language: `hub/proto/` and `psp/src/proto.c`. They must stay
  byte-for-byte compatible; update `docs/PROTOCOL.md` in the same commit as any wire change.
- Little-endian integers on the wire.
- Every hub action that touches an agent or the shell is appended to an audit log.
- Hub config via a single `hub.toml`; secrets (PSK, keys) never committed. `.gitignore` them.
- Ask the user before deploying to EC2 or changing security groups.

## Open questions for the user

Keep the current list in `docs/HANDOFF.md` ("Still open"). Known answers: PSP-3000, firmware 6.61,
ARK-4 live CFW (see PSP_SETUP.md).
