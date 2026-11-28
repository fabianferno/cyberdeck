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

## M3: network bench (plaintext, LAN only)

Measures RTT and throughput from the real PSP so frame rate and chunk sizes can be chosen.

1. On the Mac: `go run ./tools/benchhub` (listens on `:7879`, unencrypted, serves bench data only).
   Allow incoming connections if macOS asks.
2. `make psp` builds `psp/EBOOT.PBP`.
3. PSP in USB mode: copy `psp/EBOOT.PBP` to `PSP/GAME/DECK/EBOOT.PBP` and create
   `PSP/GAME/DECK/deck.cfg`:

   ```
   # host = the Mac's LAN address; profile = which saved network connection (1 = first)
   host=192.168.1.115
   port=7879
   profile=1
   ```

   Comments must be on their own line.
4. On the PSP: create the Wi-Fi connection once under Settings → Network Settings →
   Infrastructure Mode, run ARK Loader if the PSP was powered off, then Game → Memory Stick → Deck.
5. Results appear on screen and are appended to `PSP/GAME/DECK/bench.txt`.

The PSP's portable C (`proto.c`, `bench.c`, `net_tcp.c`, `config.c`) also builds on the host;
`make test` runs it against `benchhub`.
