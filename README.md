# psp-deck

Turn a Sony PSP into a pocket cyberdeck for controlling AI agents and a remote shell.

The PSP is the **face and controls**. An EC2 box running the **hub** is the brain. They talk over a
tiny custom encrypted protocol designed for the PSP's slow 802.11b Wi-Fi and 333 MHz CPU.

```
[PSP homebrew (C, PSPSDK)] --Wi-Fi--> [phone hotspot] --internet--> [EC2 hub (Go)] --> shell, agents, LLMs
```

## Layout

| Path | What |
|---|---|
| `AGENTS.md` | Instructions for coding agents (Claude Code, Antigravity, Grok Build): constraints, build order, build/test commands, conventions. **Read first.** `CLAUDE.md` just points to it. |
| `docs/SPEC.md` | Architecture, design principles, milestones |
| `docs/PROTOCOL.md` | Wire format, handshake/crypto, message types |
| `docs/UI.md` | Screens, character grid, palette, controls |
| `docs/PSP_SETUP.md` | Getting the PSP to run homebrew, Wi-Fi notes, dev loop |
| `hub/` | Go server on EC2: `proto` (handshake, framing, codecs, glyph mapping), `server` (auth, PING, bench, TERM, AGENTS, sessions), `term` (PTY + VT emulator → cells, frame pacing), `agents` (adapter interface, manager, demo adapter), `audit` |
| `psp/` | PSP homebrew app in C: Monocypher handshake/AEAD, self-test, cell renderer, AGENTS tab with approvals, TERM tab with d-pad keyboard, reconnect/resume, bench |
| `tools/deckcli/` | Go client that stands in for the PSP on a Mac: `ping`, `bench`, `term`, `agents` |
| `tools/benchhub/` | Dev-only plaintext bench server for the M3 LAN test (never the real hub) |
| `tools/font/` | Generates the PSP font atlas and the hub's matching glyph table |
| `test-vectors/` | Crypto/protocol vectors shared by the Go and C sides (generated: `make vectors`) |

UI mockups: https://claude.ai/artifact/2D6xKTycJdPoV27aPiLZz4

## Tests

`make doctor` checks the toolchain first and says how to fix anything missing.

`make test` runs the Go tests (including the PSP's C clients built for the host and driven against
the real hub) and the host builds of the PSP's portable C: the vector self-test, renderer, keyboard
and line editor, config parser. Needs Go, a C compiler and bash. `make psp` builds the EBOOT
(Docker, `pspdev/pspdev`).

## Running locally

```sh
go run ./hub genkey                       # writes deck.key (32 random bytes, git-ignored)
cp hub/hub.example.toml hub.toml          # then set listen = "127.0.0.1:7878" for local use
go run ./hub -config hub.toml

go run ./tools/deckcli -key deck.key ping
go run ./tools/deckcli -key deck.key bench -bytes 262144 -chunk 1024
go run ./tools/deckcli -key deck.key term          # the shell, as the PSP sees it (Ctrl-] quits)
go run ./tools/deckcli -key deck.key agents        # agents and approvals (demo_agents = true in hub.toml)
go run ./tools/deckcli -key deck.key agents -approve 1 -note "ship it"
```

The shell runs as the user the hub runs as. Every shell action is appended to `audit.log` (next to
`hub.toml`, JSON lines). Testing on the PSP: `docs/PSP_SETUP.md`, "Test session".

## The key

`deck.key` is the only secret: the same 32-byte file sits next to `hub.toml` and on the PSP at
`ms0:/PSP/GAME/DECK/deck.key`. Anyone holding it can reach the hub. **If the PSP is lost or the
key leaks:** run `go run ./hub genkey -out deck.key.new`, replace `deck.key` on the hub with it,
restart the hub, and copy the new file to the (new) PSP. The old key stops working immediately.
