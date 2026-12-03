# PSP setup & dev loop

## Running homebrew

The PSP must run unsigned code. Current route: **ARK-4** (https://github.com/PSP-Archive/ARK-4),
which supports basically all models and firmwares. Older 6.60/6.61 route: PRO-C / LME.
Fill in once known:

- Model: **PSP-3000** (8 GB Memory Stick, FAT32; no custom firmware installed as of 2026-11-29)
- Firmware: **6.61 + ARK-4 v4.20.69 r206** (final ARK-4 release), installed 2026-11-29 as a *live* CFW:
  `PSP/SAVEDATA/ARK_01234` + `PSP/GAME/ARK_Loader`. Re-run **ARK Loader** from Game → Memory Stick
  after every full power-off (sleep is fine). No cIPL / permanent patch installed.

The app installs to `ms0:/PSP/GAME/DECK/EBOOT.PBP`. Connect over USB (Settings → USB Connection) and the
memory stick mounts on the Mac like a drive.

## Wi-Fi

- 2.4 GHz, 802.11b only. Security: WEP, WPA-PSK (TKIP) or WPA-PSK (AES). WPA3-only or 5 GHz-only
  networks won't work.
- An iPhone hotspot with "Maximize Compatibility" on usually works. Android: 2.4 GHz, WPA2-Personal.
- Create the connection once in the PSP's Network Settings. The app uses that profile (or calls the
  netconf utility dialog).

## Toolchain

- pspdev: https://github.com/pspdev/pspdev. On macOS the Docker image is easiest:
  `docker run --rm -v "$PWD":/src -w /src/psp pspdev/pspdev make`
- Networking init sequence (sketch): load the net modules with `sceUtilityLoadNetModule` (COMMON, INET) →
  `sceNetInit` → `sceNetInetInit` → `sceNetApctlInit` → connect (netconf dialog or
  `sceNetApctlConnect(profile)`) → wait for `PSP_NET_APCTL_STATE_GOT_IP` → BSD sockets.
- Input: `sceCtrlReadBufferPositive`. Graphics: sceGu with a texture atlas for the 8×8 font.

## Dev loop

1. **deckcli on the Mac** for the protocol, hub and rendering logic (fastest).
2. **PPSSPP** with networking enabled, to run the real EBOOT against a local hub.
3. **Real PSP** over the hotspot to an EC2 hub, for bench numbers and final testing.

Optional: PSPLink / psplinkusb for loading builds and reading stdout over USB without copying files.

## Test session: bench (M3/M4) and shell (M6)

One app (`psp/EBOOT.PBP`, `make psp`) does everything. On start it runs the crypto/protocol
**self-test** (every Go-generated vector, on the device's MIPS CPU), times the crypto, then shows a
menu:

| Button | What |
|---|---|
| ✕ | **The deck**: AGENTS (home) and TERM on the hub over the encrypted link (needs `deck.key`, self-test must pass) |
| △ | **Encrypted** bench against the hub (`host:port`) |
| □ | **Plaintext** bench against `tools/benchhub` (`host:bench_port`, LAN only; shown only if `bench_port` is set) |
| SELECT | Run the self-test again |
| ○ | Exit |

Both benches measure 10 pings, then 128 KB at chunk sizes 128 … 4096. Results are shown and appended
to `PSP/GAME/DECK/bench.txt`, with the mode and (for encrypted runs) the crypto timings.

### 1. On the Mac

Run both servers (two terminals):

```sh
go run ./hub genkey                    # once: writes deck.key (git-ignored)
cp hub/hub.example.toml hub.toml       # once; keep listen = ":7878"
go run ./hub -config hub.toml          # encrypted hub on :7878 (shell runs as you; audit.log next to hub.toml)
go run ./tools/benchhub                # plaintext bench server on :7879
```

Allow incoming connections if macOS asks. Optional sanity check from the Mac, before the PSP:
`go run ./tools/deckcli -key deck.key term` (Ctrl-] quits) — the same shell the PSP will get.

### 2. Copy to the PSP

`make psp`, then with the PSP in USB mode copy into `PSP/GAME/DECK/`:

- `psp/EBOOT.PBP` → `EBOOT.PBP`
- the hub's `deck.key` → `deck.key` (exactly 32 bytes; the same file the hub uses)
- a `deck.cfg`:

  ```
  # host = the Mac's LAN address; profile = which saved network connection (1 = first)
  host=192.168.1.115
  port=7878
  bench_port=7879
  profile=1
  ```

  Comments must be on their own line. **Changed since the first M3 build:** `port` is now the
  encrypted hub (default 7878) and benchhub moved to `bench_port`. An old file with `port=7879`
  makes ✕/△ fail with "handshake failed … port is not the hub" after 5 s.

### 3. On the PSP

Create the Wi-Fi connection once under Settings → Network Settings → Infrastructure Mode, run ARK
Loader if the PSP was powered off, then Game → Memory Stick → Deck.

1. First screen: `self  N/N vector checks passed` in green. A red FAIL line means the C crypto
   disagrees with the Go hub on this CPU: stop and report it (with the crypto timing lines).
2. □ (plaintext bench), then △ (encrypted bench). Report both blocks from `bench.txt`.
3. ✕ (the deck). AGENTS opens first: with `demo_agents = true` (the example hub.toml) there are
   five fake agents, and after 3 s two approvals ("2 NEEDS YOU · SELECT"). Try: SELECT opens the
   oldest (a PROD migration): tap ✕ (nothing happens), then hold ✕ for a second (the bar fills,
   it is approved, "deploy" goes RUN → DONE). SELECT again, □ to type a note, START, ○ to deny.
   △ on an agent shows its detail; □ sends it a command (try `restart` on "scraper"). New approvals
   come 45 s after both are answered; START snoozes one for 10 minutes.
4. R switches to TERM. Expected: the status bar, a shell prompt, "LINE MODE · LOCAL ECHO", the keyboard.
   Try: type `ls` with the d-pad and ✕, START to run it; L to recall it; SELECT for raw mode and
   run `top` or `vim` (○ hides the keyboard so the d-pad sends arrows); `exit` ends the shell.
   Note the E2E RTT and K/s in the status bar while `ls -la /usr/bin` scrolls.
   △ opens the macros menu (the example hub.toml has four): pick one with the d-pad, ✕ puts it on
   the line, START runs it.

TERM controls (keyboard shown / hidden):

| Button | Keyboard shown | Keyboard hidden |
|---|---|---|
| D-pad | move on the keyboard | line mode: ↑↓ history, ←→ cursor · raw mode: arrow keys |
| ✕ | type the key | show the keyboard |
| ○ | hide the keyboard | back to AGENTS |
| □ | backspace | backspace |
| START | ENTER (send the line) | ENTER |
| L / R | line mode: history / TAB-complete · raw mode: ← / → | same |
| SELECT | toggle line / raw mode | same |
| △ | macros menu | macros menu |

Keyboard layers (the key left of ENTER): abc → ABC → 123 → #+= → abc; every printable ASCII
character is on one of them. `^C`, `ESC` and `TAB` are on the bottom row.

If the link drops, the status bar shows LINK LOST / CONNECTING, the hint bar says what the
reconnect is waiting for (WLAN SWITCH OFF, WIFI JOINING / SCANNING / GETTING IP, HUB NOT
REACHABLE, RESUME FAILED), and the PSP retries by itself (1 s,
2 s, 4 s, then every 10 s; ✕ retries at once). On reconnect it RESUMEs the **same shell**, which kept
running on the hub ("link back: same shell"), and AGENTS is refreshed. ○ while the link is down
goes back to the menu; the shell stays on the hub for `session_ttl` (30 min), and so it does when
you leave with ○ from AGENTS: ✕ in the menu resumes it. After `exit`, START in TERM opens a new
shell. To try it: start `top`, walk out of Wi-Fi range or switch the
WLAN switch off for a few seconds, then back on.

The app also writes `deck.seed` (64 random bytes, refreshed every start) to help seed its RNG; it
is not secret material you need to manage, but don't share it.

The PSP's portable C (`proto.c`, `screen.c`, `render.c`, `ui.c`, `kbd.c`, `lineedit.c`,
`termclient.c`, `bench.c`, `rng.c`, `selftest.c`, `config.c`, `net_tcp.c`) also builds on the host:
`make test` runs the self-test and drives the C clients against both `benchhub` and the real hub
(`hub/server/cclient_test.go`, which also renders `build/term.ppm`, the screen the PSP will show).
