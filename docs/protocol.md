# Say's call protocol

This is the protocol two Say nodes speak in a call between people, as
protocol version 24 has it. It is what the code does today
(`network/tcp`, `network/udp`, `network/datagram`); services add to it
(`docs/services.md`). A change to anything here that a peer of the
previous version cannot handle is a new protocol version
(`ProtocolVersion` in `network/tcp/hello.go`, with a line in its history).

## Layers

```
┌───────────────────────────────────────────────────────────────┐
│ Call            HELLO / RING / OK …, control frames (TCP)      │
│                 voice and video datagrams (UDP)                │
├───────────────────────────────────────────────────────────────┤
│ Yggdrasil       addresses from keys, end-to-end encryption,    │
│                 routing; a direct link during a call           │
└───────────────────────────────────────────────────────────────┘
```

- **Identity is the address.** A node's Yggdrasil address is derived from
  its key, and Yggdrasil encrypts every connection end to end: a connection
  from an address is that node. The protocol carries no passwords, tokens
  or signatures.
- **Port 7777**, TCP and UDP, unless a contact's card gives another
  (`say://[address]:port`).
- **One call at a time.** A node in a call answers another caller `BUSY`.

## Conventions

- A **line** is UTF-8 text ending in `\n` (a `\r` before it is ignored).
- A **handshake line** is `VERB name\tfields\n`: the verb, a space, the
  name a side gives (any text but a tab), a tab, then fields separated by
  spaces. A **field** is `key=value`; a value is one word. Values that may
  hold anything (`dial`, `svc`, `reason`) are percent-encoded. Unknown
  fields are ignored; a line without the tab and fields comes from a peer of
  protocol 1.
- A **frame** is `[type: 1 byte][length: 2 bytes, big endian][payload]`, at
  most 65 535 bytes of payload. Unknown types are ignored.
- Numbers in frames and datagrams are big endian unless said otherwise.

## A connection's first line

The caller opens a TCP connection to the peer's address and port and sends
one line. The one called reads it within 10 s.

| First line | What it is | Answer |
| --- | --- | --- |
| `HELLO …` | a call (below) | the handshake |
| `PING` | presence: does Say run here? | `PONG <app version> <protocol>\n`, then close. No call begins and the line is not taken |
| `ACCOUNT …` | an account request to a service (protocol 22, `docs/services.md`) | a service: one line, then close; a person's Say: `INCOMPATIBLE` |
| anything else | a peer before protocol versions | `INCOMPATIBLE …`, then close |

## The handshake

### The caller's line

```
HELLO Anna\tproto=24 min=24 app=3.0.5 codec=amrnb
```

| Field | Meaning |
| --- | --- |
| `proto=` | the protocol version it speaks |
| `min=` | the oldest version it talks to |
| `app=` | its Say version (left out in ghost mode) |
| `codec=` | the codec of the voice it sends: `amrnb` |
| `view=mono` | it shows video through a filter that keeps only brightness: the picture may come without colour |
| `ghost=1` | ghost mode: the name is `ghost`, no version, no card, no direct link |
| `video=0` | a voice call: both cameras start off (either side may turn its own on) |
| `dial=` | what it asks a service for (protocol 21, services only) |

### The answers

The one called answers with lines of the same form (`VERB name\tfields`),
its own fields in them.

| Answer | When | Then |
| --- | --- | --- |
| `INCOMPATIBLE …` | the versions do not fit: the caller's `proto` is below the callee's `min`, or the callee's `proto` below the caller's `min` | the connection closes |
| `BUSY name` (no fields) | the callee is in a call | the connection closes |
| `RING …` | at once, to a caller of protocol 17 on: it rings there; the line is now taken | the caller waits for the next line up to 30 s |
| `OK …` | the user answered | the call begins |
| `DECLINED …` | the user declined, or nobody answered in 35 s | the connection closes |

- **Ghost mode.** A callee that may answer in ghost mode (the caller is in
  it, or the user answered this caller in it last time) gives the name
  `ghost` in its `RING`. An `OK` with `ghost=1` means the callee answered in
  ghost mode.
- **Waiting.** The caller waits 10 s for the first answer, then 30 s after
  `RING`, and hangs up by closing the connection. The callee rings 5 s
  longer than that, so the caller's end comes first. The callee learns of
  a caller who hung up from the closed connection.
- **The same caller again.** A peer that connects again after a lost call
  replaces its own old call; it does not get `BUSY`.

## After OK

The connection now carries frames both ways until the call ends. At the
start each side:

1. sends its card (frame `0x12`), unless either side is in ghost mode;
2. sends the size it shows the other's video at (frame `0x05`);
3. if it does not play the other's sound, says so (frame `0x13` with 0);
4. starts pinging (frame `0x03`, every 2 s);
5. starts its voice and video over UDP (below).

The caller may ask Yggdrasil for a direct link to the callee (below);
that is not part of these frames.

## Control frames

| Type | Name | Direction | Payload |
| --- | --- | --- | --- |
| `0x03` | ping | either | 8 bytes: an id |
| `0x04` | pong | either, in answer | the ping's 8 bytes, then 2 bytes: the percentage (0–100) of the other's voice and of its video lost in the last seconds (0: not known). A pong of 8 bytes is from an older peer |
| `0x05` | size | receiver → sender of video | `TEXT`, columns (2 bytes), rows (2 bytes), and `P` if it shows video in pixels, not in text cells. `0×0`: it shows none of the sender's video, and none is sent until it asks for a size again |
| `0x06` | chat | either | a chat message: UTF-8 text |
| `0x07` | file offer | sender → receiver | file id (4 bytes), size (8 bytes), name's length (2 bytes, 1–255), name |
| `0x08` | file chunk | sender → receiver | file id (4), offset (8), up to 60 KiB of data |
| `0x09` | file end | sender → receiver | file id (4) |
| `0x0a` | file result | receiver → sender | file id (4), status (1: 0 saved, 1 failed, 2 declined, 3 stopped by the receiver), a message (UTF-8, may be empty) |
| `0x0b` | bye | either | empty: the call is over |
| `0x11` | video control | receiver → sender of video | a video control message (below) |
| `0x12` | card | either, once | the side's own vCard (names, devices), at most 32 KiB. Only the first in a call is taken; none in ghost mode |
| `0x13` | hearing | receiver → sender of voice | 1 byte: 1, it plays the sender's sound; 0, it does not, and no voice is sent until 1 |
| `0x14` | service | either | a service message (protocol 21, `docs/services.md`) |
| `0x15` | file accept | receiver → sender | file id (4): the file offered is taken, send it |
| `0x16` | file stop | sender → receiver | file id (4): the file offered or coming is stopped |

`0x01` and `0x02` (voice and video over TCP) are reserved and not sent:
media goes over UDP. `0x0c`, `0x0f` and `0x10` were video control frames
before protocol 7 and are not sent.

### A file

1. The sender offers it: `0x07`. The receiver shows the offer.
2. The receiver takes it (`0x15`) or declines it (`0x0a`, status 2). An
   offer unanswered while the call lasts waits until the call ends.
3. The sender sends chunks (`0x08`) in order, then `0x09`. It paces them by
   the round trip of its pings (sent every 250 ms while a file goes), so
   the call's voice and video keep their delay.
4. The receiver answers `0x0a`: 0 saved, 1 failed (with why).
5. Either side may stop it while it goes: the sender with `0x16`, the
   receiver with `0x0a` status 3. A new offer replaces a file still coming.

### Video control messages (`0x11`)

The first byte is the kind; little-endian numbers here (`network/udp/
video_layers.go`).

| Kind | Payload | Meaning |
| --- | --- | --- |
| 1 recover | band, grid, frame id (2) | a frame was lost: code the next against the newest one decoded |
| 2 acks | grid, then band and frame id (2) for each acknowledged | frames decoded (after a loss, for a while) |
| 3 keyframe | band, grid, frame id (2) | send a keyframe |
| 4 report | bytes of the last second (4), loss (1, of 255), queue (ms, 2), newest media index (2), flags (1: nothing came, 2: silent) | for the sender's rate |

## Keepalive and the end

- Each side pings every 2 s and answers every ping with a pong at once.
  The round trip is measured on the sender's own clock.
- Nothing from the other side for 10 s (no pong, no datagram) and the
  call is lost. A caller may dial again.
- **Hanging up:** send a bye (`0x0b`), wait 300 ms so it gets through,
  close the connection. A closed connection alone also ends the call.

## Media over UDP

Voice and video go as UDP datagrams between the two sides' Say ports. The
caller sends to the callee's address and port. The callee sends nothing
until the caller's first datagram comes, then sends to the address and port
it came from.

### The datagram header

Every datagram starts with 2 bytes: the kind in the top bit (0 voice,
1 video) and a 15-bit **media index**, the sender's clock in 4 ms ticks
since its call began, wrapping every 131 s.

### Voice

AMR-NB, 8 kHz mono, 20 ms frames (5 ticks), mode 12.2 kbit/s, RFC 4867
octet-aligned, with DTX (a SID frame now and then in silence, nothing
between). A frame not sent still moves the clock. The receiver's decoder
reads any AMR-NB mode.

A voice datagram carries a bundle of consecutive frames:

```
count   1 byte, 1..8
lens    count-1 uvarints: every frame's length but the last
frames  frame k has the media index first + 5·k
```

Say bundles two frames (40 ms) and sends a lone frame after 30 ms.

### Video

```
seq     1 byte: the datagram counter (loss)
flags   1 byte: 1 = voice frames follow
voice   if flagged: the first voice frame's media index (2 bytes), the
        bundle's length (uvarint), the bundle (as above)
band    1 byte: the band's number
grid    1 byte: the grid's number
rows    1 byte: the grid's rows
bands   1 byte: its bands
bseq    1 byte: the band's own frame counter
frame   the rest: the coded frame
```

A frame is Say's cell coder's (`codec`) or Babe's smooth coder's (mark
`BSP1`, module `github.com/svanichkin/babe`). Their formats are those
packages': the protocol version changes when either does.

The sender codes for the size the receiver asks (`0x05`), at the rate its
reports (`0x11` kind 4) allow, and sends no video while the receiver asks
`0×0`, nor voice while it says it does not hear (`0x13` 0).

## Direct links and ghost mode

The direct link is Yggdrasil's, not a frame of this protocol. A node keeps
its local network and direct links off at rest. A call turns them on for
its time, as the settings allow:

- each side allows the other a direct link: the callee just before its
  `OK`, the caller once `OK` has come;
- the caller then asks Yggdrasil for it, through the two NATs (UDP hole
  punching, the public address learnt from STUN);
- the end of the call takes the allowance back.

In ghost mode, on either side, nothing is turned on: neither side learns
the other's IP address. Ghost mode also leaves out the name, the version
and the card.

## Versions

- A side talks to a peer if the peer's `proto` is at least its own `min`,
  and its own `proto` at least the peer's `min`.
- Now: protocol 24, oldest talked to 24 (the video formats of older peers
  are gone).
- The history of every version is in `network/tcp/hello.go`.

## In the code

| Part | Where |
| --- | --- |
| First line, handshake, answers | `network/tcp/hello.go`, `server.go`, `client.go`, `ring.go`, `presence.go`, `call_owner.go` |
| Frames | `network/tcp/utils.go` (types, reading, bye), `keepAlive.go`, `termSize.go`, `hear.go`, `card.go`, `chat_file.go`, `service.go` |
| Datagrams | `network/datagram` (header, voice bundle), `network/udp` (voice, video bands, video control) |
| Direct links | `core/links.go`, `network` |
