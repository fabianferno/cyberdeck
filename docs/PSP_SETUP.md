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

## M3 + M4: network bench, plaintext and encrypted

One app (`psp/EBOOT.PBP`, `make psp`) does both. On start it runs the crypto/protocol **self-test**
(every Go-generated vector, on the device's MIPS CPU) and times the crypto, then waits for a button:

| Button | What |
|---|---|
| ✕ | **Encrypted** bench against the real hub (`host:port`, needs `deck.key`, self-test must pass) |
| □ | **Plaintext** bench against `tools/benchhub` (`host:bench_port`, LAN only; shown only if `bench_port` is set) |
| △ | Run the self-test again |
| ○ | Exit |

Both benches measure 10 pings, then 128 KB at chunk sizes 128 … 4096. Results are shown and appended
to `PSP/GAME/DECK/bench.txt`, with the mode and (for encrypted runs) the crypto timings.

1. On the Mac, run both servers (two terminals):

   ```sh
   go run ./hub genkey                    # once: writes deck.key (git-ignored)
   cp hub/hub.example.toml hub.toml       # once; keep listen = ":7878"
   go run ./hub -config hub.toml          # encrypted hub on :7878
   go run ./tools/benchhub                # plaintext bench server on :7879
   ```

   Allow incoming connections if macOS asks.
2. `make psp` builds `psp/EBOOT.PBP`.
3. PSP in USB mode: copy into `PSP/GAME/DECK/`:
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
   makes ✕ fail with "handshake failed … port is not the hub" after 5 s.
4. On the PSP: create the Wi-Fi connection once under Settings → Network Settings →
   Infrastructure Mode, run ARK Loader if the PSP was powered off, then Game → Memory Stick → Deck.
5. Check the first screen: `self  N/N vector checks passed` in green. A red FAIL line means the C
   crypto disagrees with the Go hub on this CPU: stop and report it.
6. Press □ (plaintext), then ✕ (encrypted). Report both blocks from `bench.txt`.

The app also writes `deck.seed` (64 random bytes, refreshed every start) to help seed its RNG; it
is not secret material you need to manage, but don't share it.

The PSP's portable C (`proto.c`, `bench.c`, `screen.c`, `rng.c`, `selftest.c`, `config.c`,
`net_tcp.c`) also builds on the host: `make test` runs the self-test and drives the C client against
both `benchhub` and the real hub (`hub/server/cclient_test.go`). You can run the same client from
the Mac: `cc -Ipsp/src -Ipsp/src/monocypher psp/tests/host_bench.c psp/src/{proto,bench,net_tcp,rng}.c
psp/src/monocypher/monocypher.c -o host_bench && ./host_bench -k deck.key 127.0.0.1 7878`.
