# PROTOCOL v0

Transport: one long-lived TCP connection, PSP → hub. Little-endian. Set TCP_NODELAY on both ends and
batch writes yourself.

## 1. Handshake

Shared: 32-byte `PSK`. Primitives (Monocypher ⇄ Go x/crypto):

| Use | Monocypher 4 | Go |
|---|---|---|
| Key exchange | `crypto_x25519` | `curve25519.X25519` |
| KDF | `crypto_blake2b_keyed` (64-byte out) | `blake2b.New512(key)` |
| AEAD | `crypto_aead_lock/unlock` (XChaCha20-Poly1305) | `chacha20poly1305.NewX` |

> **Proven:** `psp/src/proto.c` implements the client handshake and AEAD framing with the vendored
> Monocypher 4.0.3. `make test` runs `psp/src/selftest.c` on the host (HELLO/CONFIRM bytes, session
> keys, every frame vector, the first frame in each direction, message packing, screen diffs; all
> byte-for-byte equal to the Go output) and drives the C client against the real Go hub
> (`hub/server/cclient_test.go`). The PSP runs the same self-test at start-up. Monocypher returns the
> tag separately; on the wire it follows the ciphertext, which is what Go's `Seal` produces.

```
C → S  HELLO   : magic "DK" | ver u8 (=0) | e_c[32] | nonce_c[16]
S → C  WELCOME : e_s[32] | nonce_s[16] | confirm_s[16]
C → S  CONFIRM : confirm_c[16]
```

Sizes: HELLO 51 bytes, WELCOME 64, CONFIRM 16. To resume a session the client sends a RESUME
message as its first encrypted frame, so the session ID never crosses the wire in the clear.

```
dh      = X25519(e_c_priv, e_s_pub)            // same value on both sides
okm     = BLAKE2b-512(key=PSK, dh || e_c || e_s || nonce_c || nonce_s)
k_c2s   = okm[0:32]
k_s2c   = okm[32:64]
confirm_s = BLAKE2b-128(key=k_s2c, "srv-confirm")
confirm_c = BLAKE2b-128(key=k_c2s, "cli-confirm")
```

The client's ephemeral key and nonce come from `seed = random[48]`: private key first, then nonce
(the Go client reads them in the same order, which is how the vectors pin HELLO). The client gives up
if WELCOME has not arrived within 5 s.

Wrong PSK → confirm mismatch → close. The hub must not reveal why (bad magic, version, key and PSK
all look the same: the connection closes). Confirm values are compared in constant time.

Both sides must reject an all-zero `dh` (a low-order peer key). Go's `curve25519.X25519` returns an
error; Monocypher's `crypto_x25519` does not check, so the C client compares `dh` against 32 zero
bytes itself.

## 2. Framing (after handshake)

```
frame = len u16 (ciphertext+tag length) | ciphertext | tag[16]
nonce = 24 bytes: counter u64 LE, then zeros   (per-direction counter, starts at 0, never reused)
```

Nonces are implicit (not sent). A counter overflow or decrypt failure closes the connection. No
associated data is used. `len` is at least 16 and at most 65,535, so a frame carries up to 65,519
plaintext bytes. Key `k_c2s` is used for client → hub frames and `k_s2c` for hub → client.

The plaintext of each frame is zero or more packed messages:

```
type u8 | chan u8 | plen u16 | payload[plen]      (repeated until the plaintext ends)
```

Packing lets related messages (for example SCREEN_DIFF + CURSOR) share one frame and one tag. A
frame whose plaintext ends in the middle of a message is a protocol error.

## 3. Message types (v0)

| Type | Name | Dir | Payload |
|---|---|---|---|
| 0x01 | PING | ↔ | t u32 (ms) |
| 0x02 | PONG | ↔ | t u32 (echo) |
| 0x03 | ACK | C→S | frame_seq u16 |
| 0x04 | RESUME | C→S | session_id[16]; only valid as the first message after the handshake |
| 0x05 | SESSION | S→C | session_id[16], resumed u8 (0/1); see "Sessions" |
| 0x10 | OPEN | C→S | kind u8 (1 TERM, 2 AGENTS, 3 CHAT, 4 LOGS, 5 BENCH); the channel is the header's `chan` |
| 0x11 | CLOSE | C→S | — (the channel is the header's `chan`) |
| 0x20 | SCREEN_FULL | S→C | seq u16, cols u8, rows u8, cells[cols*rows] |
| 0x21 | SCREEN_DIFF | S→C | seq u16, base_seq u16, runs… |
| 0x22 | CURSOR | S→C | col u8, row u8, visible u8 |
| 0x30 | INPUT_LINE | C→S | len u8, utf8 bytes (≤240) |
| 0x31 | INPUT_KEY | C→S | key u8, mods u8 (raw mode; arrows, ^C, ESC, TAB…) |
| 0x32 | MACROS | S→C | n u8, { label, text } × n (strings: len u8 + bytes); see "TERM channel" |
| 0x40 | AGENT_LIST | S→C | n u8, { id u8, state u8, name_len u8, name, sum_len u8, sum } × n |
| 0x41 | AGENT_UPDATE | S→C | same as one entry |
| 0x42 | APPROVAL_REQ | S→C | id u16, agent u8, prod u8, title, n_kv u8, {k, v}×n (strings: len u8 + bytes) |
| 0x43 | APPROVAL_RESP | C→S | id u16, decision u8 (1=approve, 0=deny, 2=snooze), note (len u8 + bytes) |
| 0x44 | AGENT_CMD | C→S | agent u8, cmd (len u8 + bytes) |
| 0x45 | DETAIL_REQ | C→S | what u8 (1 agent, 2 approval), id u16 → hub replies with a SCREEN_FULL on the same channel (see "AGENTS channel") |
| 0x46 | APPROVAL_DONE | S→C | id u16, outcome u8 (0 denied, 1 approved, 2 snoozed, 3 expired, 4 withdrawn) |
| 0x50 | NOTIFY | S→C | level u8 (info/warn/err), text (len u8 + bytes, ≤60) |
| 0x60 | BENCH_REQ | C→S | bytes u32, chunk u16 |
| 0x61 | BENCH_DATA | S→C | raw bytes |
| 0x62 | BENCH_DONE | S→C | — |

Enumerations: agent state 0 RUN, 1 IDLE, 2 WAIT, 3 FAIL, 4 DONE. NOTIFY level 0 info, 1 warn, 2 err.

**INPUT_KEY codes.** Printable ASCII 0x20–0x7E is sent as itself. Others: TAB 0x09, ENTER 0x0D, ESC
0x1B, BACKSPACE 0x7F, UP 0x80, DOWN 0x81, LEFT 0x82, RIGHT 0x83, HOME 0x84, END 0x85, PGUP 0x86,
PGDN 0x87, DEL 0x88, INS 0x89. `mods` bits: 0 CTRL, 1 ALT, 2 SHIFT. ^C is `'c'` + CTRL. The hub
turns these into terminal bytes (arrows follow the program's cursor-key mode); unknown codes are
ignored.

**INPUT_LINE** is written to the shell followed by CR. To hand the shell a partial line (e.g. before
TAB completion), the PSP sends the characters as INPUT_KEYs instead.

### TERM channel

`OPEN(kind=TERM)` starts a shell on a PTY (one per session) sized `60 × term_rows` (hub.toml,
default 26: the PSP draws its line editor and keyboard in rows 27–32). The hub then streams the
screen:

- Every frame is `SCREEN_FULL` or `SCREEN_DIFF`, followed in the same frame by `CURSOR`.
- **One frame in flight.** The hub sends the next frame only after the PSP has ACKed the previous
  one, and at most `term_fps` per second (default 20). Changes made in the meantime are coalesced:
  the next frame shows the latest screen, never the states in between.
- **ACK = the seq the PSP now holds.** After applying a frame the PSP ACKs its seq. If a diff's
  `base_seq` is not what the PSP holds, the PSP drops it and ACKs the seq it does hold; the hub
  sees a seq it did not just send and answers with `SCREEN_FULL`. Seq 0 is never used for a frame.
- The hub sends `SCREEN_FULL` instead of a diff whenever the diff would be larger.
- When the shell exits the hub sends its final screen, `NOTIFY(warn, "shell exited")`, and closes
  the channel. `CLOSE` from the PSP hangs up the shell; a dropped connection does not (see
  "Sessions").
- **Macros.** If hub.toml has `[[macro]]` entries, the hub sends `MACROS` on the TERM channel
  right after a successful OPEN, before the first frame (none if there are no macros; not resent on
  RESUME: the PSP keeps them). Labels and texts are printable ASCII (checked when hub.toml is
  loaded). The PSP's △ menu puts a macro's text into the line editor (raw mode: sends it as
  INPUT_KEYs) and never adds ENTER, so running a macro is an ordinary INPUT_LINE: audited like any
  other, no message of its own.
- Every OPEN, CLOSE, INPUT_LINE and INPUT_KEY on a TERM channel is written to the audit log
  before it is acted on; if the audit log cannot be written the input is refused with an error
  NOTIFY.

Strings are `len u8 + bytes` in font-atlas encoding (ASCII is unchanged; glyphs are 0x80+, see the
code table in UI.md, generated with the PSP font by `tools/font/mkfont.py`).
The hub converts from UTF-8; the PSP never does. Size limits, enforced by both encoder and decoder
so the PSP can use fixed buffers:

| Field | Max bytes |
|---|---|
| INPUT_LINE text, APPROVAL_RESP note, AGENT_CMD cmd | 240 |
| MACROS entries; label / text | 12; 16 / 120 |
| NOTIFY text | 60 |
| Agent name / summary | 14 / 40 |
| AGENT_LIST entries | 32 |
| APPROVAL_REQ title | 48 |
| APPROVAL_REQ detail lines; key / value | 4; 12 / 44 |

A payload with missing or trailing bytes, or an unknown type, is a protocol error.

### AGENTS channel

`OPEN(kind=AGENTS)` (one per connection; error NOTIFY if the hub has no agents configured). The hub
then keeps the PSP's view equal to its **latest state**, never replaying a backlog: at most one frame
every 250 ms, with changes in between merged.

- First frame: `AGENT_LIST` (every agent; IDs 1–32 are stable for the hub's lifetime), then an
  `APPROVAL_REQ` for each pending approval, oldest first.
- Then only changes: `AGENT_UPDATE` for an agent whose state or text changed, `APPROVAL_REQ` for a
  new approval, `APPROVAL_DONE` when one leaves the queue (whoever decided it, or because it
  expired, was snoozed or was withdrawn by its agent). An agent entering FAIL or DONE, and a new
  approval, also get a short `NOTIFY` (warn/info).
- `APPROVAL_RESP`: decision 1 approve, 0 deny, 2 snooze (hidden for 10 min, then sent again as a
  new `APPROVAL_REQ` with the same id). The PSP enforces the 1 s hold for `prod=1`; the hub trusts
  it. A decision on an unknown id gets an error NOTIFY. A failed delivery to the agent keeps the
  approval pending.
- `AGENT_CMD`: free text to the agent ("restart", "pause", …); answered with an info NOTIFY, or an
  error one.
- `DETAIL_REQ` is answered with a `SCREEN_FULL` (seq 0, not ACKed) on the agents channel: the text
  word-wrapped to 60 columns, at most 30 rows, first row bold accent. The PSP shows it until the
  user goes back; it is not part of any TERM frame sequence.
- Every APPROVAL_RESP and AGENT_CMD is written to the audit log before it is acted on (refused if
  the log cannot be written).

The hub converts names, summaries, titles and KV text to font-atlas bytes and cuts them to the
limits below, ending in `…` when cut.

### Sessions (shells survive a dropped link)

A **session** holds the PSP's TERM channels. The hub creates one with the first `OPEN(TERM)` on a
connection and sends `SESSION(id, resumed=0)` on channel 0 before the first frame. The id is 16
random bytes, only ever sent inside the encrypted link.

When the connection drops, the shell keeps running and the session is kept for `session_ttl`
(hub.toml, default 30 min). The PSP reconnects (backoff 1 s, 2 s, 4 s, then every 10 s), runs a new
handshake and sends `RESUME(id)` as its first message:

- Session found: the hub answers `SESSION(id, resumed=1)`, attaches it to the new connection and
  sends each open channel a `SCREEN_FULL` (the PSP's state is unknown after a drop). If the session
  was still attached to an older connection (one the hub had not yet noticed was dead), that
  connection is closed.
- Unknown or expired: `SESSION(new_id, resumed=0)`; the old shell is gone, and the PSP opens a new
  TERM in the new session.

RESUME anywhere but first is a protocol error (the connection is closed). Session creation,
resume and expiry are audit-logged.

## 4. Cells and diffs

A cell = 2 bytes: `ch u8` (font atlas index; ASCII 0x20–0x7E + custom glyphs 0x80+) and
`attr u8` indexing the 16-entry palette in UI.md: `fg` in bits 0–3, `bg` in bits 4–6, `bold` in
bit 7. Only palette entries 0–7 can be a background in hub-sent cells; entries 8+ (`warn_bg`,
`border` …) are available as backgrounds only to views the PSP draws locally.

Full screen 60×34 = 4,080 bytes before AEAD overhead. Diff `runs`:

```
row u8 | col u8 | n u8      | cells[n]   // literal run of n changed cells, n = 1..127
row u8 | col u8 | n|0x80 u8 | cell       // RLE: n copies of one cell, n = 1..127
0xFF                                     // terminator (in the row position)
```

A run never crosses a row (`col + n ≤ cols`). The PSP validates every run before applying any of
them, so a bad diff leaves the screen untouched. The hub uses RLE for repeats of 4+ cells and
bridges a single unchanged cell between two changes (2 bytes instead of a 3-byte run header). Diffs are always against
the last ACKed `seq` (`base_seq`). If the PSP's state doesn't match `base_seq`, it drops the diff
and the hub sends SCREEN_FULL.

## 5. Timers (initial values; tune after the M3 bench)

- Max frame rate: 20 fps (`term_fps`; set from the PSP bench); min interval between frames is 50 ms.
- PING every 5 s idle; connection is dead after 15 s without traffic.
- Reconnect backoff: 1 s, 2 s, 4 s, capped at 10 s. Show "LINK LOST · retrying" in the status bar.
- Session kept on hub for 30 min after disconnect (`session_ttl`); see "Sessions".

## 6. Test vectors

`test-vectors/` is generated from the Go implementation (`make vectors`) and is the contract both
sides must pass (`make test`):

| File | Contents |
|---|---|
| `handshake.json` | Keys, nonces, `dh`, derived keys, confirm values, the HELLO/WELCOME/CONFIRM bytes and the first frame in each direction |
| `frames.json` | Key, counter, plaintext and wire frame for several sizes and counters |
| `messages.json` | Every message type: payload bytes and the packed form |
| `diffs.json` | Base grid, runs and resulting grid |
| `vectors.h` | The handshake and frame vectors as C arrays (the PSP does not parse JSON) |
