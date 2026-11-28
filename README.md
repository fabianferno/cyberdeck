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
| `hub/` | Go server on EC2. Done so far: `hub/proto` (handshake, framing, codecs) and `hub/server` (auth, PING, bench channel) |
| `psp/` | PSP homebrew app in C (to be built) |
| `tools/deckcli/` | Go test client that runs on a Mac and stands in for the PSP (`ping` and `bench` so far) |
| `test-vectors/` | Crypto/protocol vectors shared by the Go and C sides (generated: `make vectors`) |

UI mockups: https://claude.ai/artifact/2D6xKTycJdPoV27aPiLZz4

## Tests

`make test` runs the Go tests and then builds the vendored Monocypher on the host and checks it
against the Go-generated vectors (needs Go and a C compiler).

## Running locally

```sh
go run ./hub genkey                       # writes deck.key (32 random bytes, git-ignored)
cp hub/hub.example.toml hub.toml          # then set listen = "127.0.0.1:7878" for local use
go run ./hub -config hub.toml

go run ./tools/deckcli -key deck.key ping
go run ./tools/deckcli -key deck.key bench -bytes 262144 -chunk 1024
```

## The key

`deck.key` is the only secret: the same 32-byte file sits next to `hub.toml` and on the PSP at
`ms0:/PSP/GAME/DECK/deck.key`. Anyone holding it can reach the hub. **If the PSP is lost or the
key leaks:** run `go run ./hub genkey -out deck.key.new`, replace `deck.key` on the hub with it,
restart the hub, and copy the new file to the (new) PSP. The old key stops working immediately.
