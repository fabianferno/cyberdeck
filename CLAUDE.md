# CLAUDE.md — psp-deck

You are building a PSP cyberdeck: a PSP homebrew client (C) + a Go hub on EC2. Read `docs/SPEC.md`,
`docs/PROTOCOL.md` and `docs/UI.md` before writing code. `docs/HANDOFF.md` has the current status.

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
7. **M7 – Agents.** Hub adapter interface + first adapter (QM on Fly.io; ask the user how it is
   controlled). Agents tab, approval prompts, notifications.
8. **M8 – Resilience/polish.** Session resume after a Wi-Fi drop, macros (△), command history (L/R),
   snooze.

## Conventions

- Keep the protocol in one place per language: `hub/proto/` and `psp/src/proto.c`. They must stay
  byte-for-byte compatible; update `docs/PROTOCOL.md` in the same commit as any wire change.
- Little-endian integers on the wire.
- Every hub action that touches an agent or the shell is appended to an audit log.
- Hub config via a single `hub.toml`; secrets (PSK, keys) never committed. `.gitignore` them.
- Ask the user before deploying to EC2 or changing security groups.

## Open questions for the user

- PSP model and firmware version (decides the CFW route; see PSP_SETUP.md).
- Which agents come first and how each is controlled today (API / CLI / webhook / Slack).
- EC2 instance details (region, OS) and which port to expose.
