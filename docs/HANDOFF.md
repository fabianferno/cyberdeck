# Handoff — state as of 2026-11-30

Checkpoint for whoever picks this up next (human or Claude). Read `CLAUDE.md` first; this file only
covers what is not obvious from the code and the other docs.

## Where things are

Branch `m1-protocol` (pushed; `main` still has only the initial commit, no PR opened yet).

| Milestone | State |
|---|---|
| M1 protocol + crypto in Go | Done. `hub/proto`, `test-vectors/`, Monocypher cross-check on host. |
| M2 hub skeleton + deckcli | Done. Handshake, PING, bench channel, per-IP handshake limiter. |
| M3 PSP net bench | **Code done, not yet run on the PSP.** No numbers exist yet. |
| M4–M8 | Not started. |

`make test` runs everything that can run without a PSP (Go tests, plus host builds of the PSP's
portable C). `make psp` builds `psp/EBOOT.PBP` and needs Docker (`pspdev/pspdev`, linux/amd64).

## The blocker: M3 needs the physical PSP

`CLAUDE.md` says to stop after M3 and report RTT and KB/s, because they set the frame rate and chunk
sizes. That step needs the PSP-3000 on the same LAN as a machine running `tools/benchhub`, so it can
only happen on the user's Mac. Procedure: `docs/PSP_SETUP.md`, section "M3".

Untested until then: everything in `psp/src/main.c` (Wi-Fi bring-up via `sceNetApctlConnect`, the
debug-screen UI, writing `bench.txt`). The rest of the PSP C is exercised on the host.

Work that does not depend on the numbers and can proceed without the device:

- M4, host side: handshake + AEAD in `psp/src/proto.c` using Monocypher, tested on the host against
  `test-vectors/vectors.h` and against a real hub (same pattern as `tools/benchhub`'s test, which
  compiles the C client with `cc`). `proto.c` is plaintext framing only today.
- M5, logic: SCREEN_FULL / SCREEN_DIFF apply in C against `test-vectors/diffs.json` (convert to a C
  header in `vectors_test.go`; the PSP must not parse JSON), font atlas, palette.
- M6, hub side: PTY + VT emulator → cell grid → `proto.AppendDiffRuns`, rendered by `deckcli`.
  The frame rate must stay a config value until the M3 numbers exist.

## Decisions made beyond the original spec

All are written into `docs/PROTOCOL.md`; listed here so they are not mistaken for givens.

- Several messages are packed into one encrypted frame: `type u8 | chan u8 | plen u16 | payload`.
- RESUME is an encrypted message (type 0x04, first frame), not plaintext inside CONFIRM.
- OPEN carries only the kind (1 TERM, 2 AGENTS, 3 CHAT, 4 LOGS, 5 BENCH); the channel is in the header.
- Diff runs: `row | col | n | cells`, RLE as `n|0x80` + one cell, terminator `0xFF`, never cross a row.
- Attr byte: fg bits 0–3, bg bits 4–6, bold bit 7, so only palette 0–7 can be a background.
- Both sides reject an all-zero X25519 result. Go's library does it; the C side must check by hand.
- Size limits, enforced on encode and decode. The KV limits (key 12, value 44, 4 lines) and the
  32-agent cap were invented here, not taken from the spec — revisit when the Agents tab is built.
- The real hub has no plaintext mode at all. `tools/benchhub` is a separate dev-only binary that
  serves bench data only, so M3's "crypto disabled" never touches the hub.

## Environment notes

- PSP: PSP-3000, firmware 6.61, ARK-4 as a *live* CFW — run ARK Loader again after every full power-off.
- Go 1.25. `golang.org/x/crypto` is pinned to v0.48.0 because newer releases need Go 1.26.
- The user's Mac has `GOSUMDB=off` globally; use `GOSUMDB=sum.golang.org` when changing dependencies.
- PSP link step: keep `LIBS = -lpsppower -lpspwlan` only. Listing libraries that `build.mak` already
  adds causes "could not fixup imports, stubs out of order".
- `deck.cfg` comments must be on their own line. `deck.key` is 32 raw bytes, same file on both ends,
  git-ignored (`hub genkey` creates it).
- PPSSPP is not installed on the Mac, so the emulator step of the dev loop has not been tried.

## Still open (ask the user)

- Which agents come first and how each is controlled (needed for M7; first adapter is QM on Fly.io).
- EC2 region, OS and port. Do not deploy or touch security groups without asking.
