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
| `CLAUDE.md` | Instructions for Claude Code: constraints, build order, conventions. **Read first.** |
| `docs/SPEC.md` | Architecture, design principles, milestones |
| `docs/PROTOCOL.md` | Wire format, handshake/crypto, message types |
| `docs/UI.md` | Screens, character grid, palette, controls |
| `docs/PSP_SETUP.md` | Getting the PSP to run homebrew, Wi-Fi notes, dev loop |
| `hub/` | Go server on EC2. `hub/proto` (handshake, framing, codecs) is done; the server is to be built |
| `psp/` | PSP homebrew app in C (to be built) |
| `tools/deckcli/` | Go test client that runs on a Mac and stands in for the PSP (to be built) |
| `test-vectors/` | Crypto/protocol vectors shared by the Go and C sides (generated: `make vectors`) |

UI mockups: https://claude.ai/artifact/2D6xKTycJdPoV27aPiLZz4

## Tests

`make test` runs the Go tests and then builds the vendored Monocypher on the host and checks it
against the Go-generated vectors (needs Go and a C compiler).
