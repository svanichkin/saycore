# Services: answering Say calls with a program

A **service** is a Say node that answers calls for something other than a
person: a gateway to the telephone network, a voice menu, a bridge to
another network. A Say user calls the service like any contact and says what
they want (for a phone gateway, the number); the service tells them how it
goes and talks to them in Say's own voice.

Services are part of Say's protocol from version 21, and their accounts
from 22. This page is the protocol; package `gate` of this module implements
the service's side in Go (see the end).

## In short

- The service runs its own Yggdrasil node and listens on Say's port (7777,
  TCP and UDP). Its address is its identity; users add it as a contact.
- The caller's address is the caller's identity: it is derived from the
  caller's key, and Yggdrasil encrypts the call end to end. No passwords or
  tokens are needed; keep a list of allowed addresses if access is limited.
- The caller asks in its handshake (`dial=`); the service accepts or refuses
  with a reason; after the answer, short text messages (frame `0x14`) carry
  the call's state one way and keys and hold the other.
- Voice is Say's: AMR-NB in 20 ms frames over UDP. A service sends no video.
- A service that charges keeps an account for each caller address: balance,
  top-ups, where to pay. Any payment method fits: the service checks its own
  proofs (an App Store receipt, a Google Play token, a crypto transfer).

## The connection

The caller opens a TCP connection to the service's address, port 7777, and
the two exchange one handshake line each (some replies come before the
last). After that the connection carries control frames until the call ends.
Voice goes as UDP datagrams between the same port on both sides.

## Handshake

A handshake line is `VERB name\tfields\n`: a verb, the name a side gives,
a tab, then space-separated `key=value` fields. Values that may contain
anything are percent-encoded (`%20` for a space). Unknown fields are
ignored.

Fields every side sends:

| Field | Meaning |
| --- | --- |
| `proto=21` | its protocol version |
| `min=19` | the oldest version it talks to |
| `codec=amrnb` | the codec of the voice it sends |
| `video=0` | no video: a voice call |

The caller's line:

```
HELLO Anna\tproto=21 min=19 app=3.1.0 codec=amrnb video=0 dial=%2B79001234567
```

| Field | Meaning |
| --- | --- |
| `dial=` | what it asks for: a phone number for a phone gateway |
| `ghost=1` | ghost mode: the name is `ghost`, the caller wants nothing of itself shown |

The service replies, in order:

1. `RING` at once: the caller then waits up to 30 s for the answer.
2. Either `OK` (the call is on) or `DECLINED` (refused), then the reason.

```
RING Phone\tproto=21 min=19 svc=phone video=0 codec=amrnb
OK Phone\tproto=21 min=19 svc=phone video=0 codec=amrnb
DECLINED Phone\tproto=21 min=19 svc=phone video=0 codec=amrnb code=404 reason=no%20such%20number
```

| Field | Meaning |
| --- | --- |
| `svc=` | what the service is: `phone` for a phone gateway; the caller shows the call as one |
| `code=` | (`DECLINED`) why, as a SIP-like status: 400 nothing to dial, 403 not allowed, 404 no such number, 480 not now, 486 busy, 503 unavailable |
| `reason=` | (`DECLINED`) the same in words |

Other replies:

- `INCOMPATIBLE …` (the line has the service's fields) to a caller whose
  version it cannot talk to (`proto` below 19), and close.
- A presence probe, the line `PING`, is answered with
  `PONG <app> <protocol>` and the connection closed: that is how Say shows a
  contact online.
- A `HELLO` without `dial=`, from an older Say or a call to the service as
  to a person, is refused: `DECLINED … code=400 reason=nothing%20to%20dial`.

## Control frames

After the handshake, both directions carry frames:
`[type: 1 byte][length: 2 bytes, big endian][payload]`.

| Type | Name | What a service does |
| --- | --- | --- |
| `0x03` | ping | the caller's keepalive, every 2 s; payload 8 bytes (an id). Answer at once with a pong |
| `0x04` | pong | the answer: the ping's 8 bytes, then two loss bytes (percent of the caller's voice and video lost; 0 if not measured) |
| `0x0b` | bye | the call is over: the other side closes the connection |
| `0x12` | card | a vCard of the side. A service may send its own once after `OK` (not to a caller in ghost mode) and ignores the caller's |
| `0x14` | service | a service message, below |

Every other type (chat, files, video control, terminal size…) is ignored by a
service. A caller that hears nothing at all, no pong and no voice, for 10 s
drops the call. The service may do the same.

## Service messages

The payload of frame `0x14` is one line of text: a verb and `key=value`
fields, values percent-encoded. Unknown verbs and keys are ignored.

From the service to the caller:

| Message | Meaning |
| --- | --- |
| `STATE s=dialing` | placing the call |
| `STATE s=ringing` | it rings at the far end |
| `STATE s=answered` | the far end answered |
| `STATE s=held` | the far end is on hold, or holds |
| `STATE s=ended code=486 reason=Busy%20Here` | over, and why (no `code` for a normal end); a bye follows |

From the caller to the service:

| Message | Meaning |
| --- | --- |
| `DTMF d=12#` | keys pressed: `0-9 * # A-D` |
| `HOLD on=1` | hold the far end; `on=0` resumes it |

## Accounts and payments

A service that charges for calls keeps an account for every caller, by the
caller's address. Protocol 22 lets the caller's app see and fill it. Each
request is a TCP connection of its own to the service's port: the app sends
one line in place of `HELLO`, the service answers one line and closes. Lines
are at most 64 KiB; values are percent-encoded; empty fields are left out.

```
ACCOUNT INFO proto=22
ACCOUNT OK balance=42 methods=apple,google,ton unit=min

ACCOUNT TOPUP method=apple proof=eyJhbGciOiJFUzI1NiIs… proto=22
ACCOUNT OK added=60 balance=102 methods=apple,google,ton unit=min

ACCOUNT DEPOSIT method=ton proto=22
ACCOUNT OK memo=3f2a…-8c41… method=ton note=1%20TON%20%3D%2030%20min to=UQB…
           uri=ton://transfer/UQB…?text=3f2a…

ACCOUNT ERR code=409 reason=already%20counted
```

| Request | Fields | Answer |
| --- | --- | --- |
| `INFO` | — | `balance=`, `unit=` (what it counts: `min`, `USD-cent`…), `methods=` (the methods taken, comma-separated) |
| `TOPUP` | `method=`, `proof=` | the payment credited: `added=` and the new balance |
| `DEPOSIT` | `method=` | how to pay: `to=` (address, account), `memo=` (what the payment must carry), `uri=` (a payment link for a wallet or a QR code), `note=` (rate, minimum) |

Every request carries `proto=22`. A refusal is `ACCOUNT ERR code= reason=`:
400 malformed, 402 payment not valid, 404 unknown method, 409 already
counted, 501 no accounts kept, 500 the service's own trouble.

**Methods are the service's.** A method is a name the service and the app
agree on, and its proof is whatever that method gives the app, passed
through as is. The protocol does not know them; for example:

| Method | Proof | The service checks |
| --- | --- | --- |
| `apple` | the transaction's JWS (StoreKit 2 `jwsRepresentation`) | Apple's signature chain, the bundle and product, `appAccountToken` |
| `google` | the purchase token (Play Billing) | the purchase with the Google Play Developer API, `obfuscatedAccountId` |
| `ton`, `btc`… | none: `DEPOSIT` says where to pay, the service watches the chain | the payment's comment or address |

**Whose payment it is.** A proof could be sent by someone else, so every
payment carries the payer's **account token**, a UUID made from the
caller's address: `account.Token(address)`, SHA-256 of
`say-account-v1 <address>`, as a version 8 UUID. The app puts it where the
method allows (Apple's `appAccountToken`, Google's `obfuscatedAccountId`, a
transfer's comment); the service credits a payment only to the caller whose
token it carries, and each payment only once.

**In a call.** A call the caller cannot pay for is refused with
`DECLINED … code=402`. A service may add `balance=` and `unit=` to its
`STATE` messages, and ends a call whose money runs out with
`STATE s=ended code=402`.

App stores have rules about selling within apps: inside an iPhone app,
call time is sold through Apple's in-app purchases, inside a Google Play
app through Play Billing; other methods are for other ways in.

## Voice

Voice is AMR-NB, as in every Say call:

- 8 kHz mono, 20 ms frames (160 samples), mode 4.75 kbit/s;
- RFC 4867 octet-aligned frames (a CMR byte and a ToC byte, then the speech
  bits), one frame per entry;
- with DTX: in silence a SID frame now and then, and nothing in between.

A service may send other modes (the caller's decoder reads any), but Say
sends 4.75.

Datagrams (package `network/datagram`) start with a 2-byte header: the
kind in the top bit (0 voice, 1 video) and a 15-bit **media index**, the
sender's clock in 4 ms ticks since its call began, wrapping. A 20 ms frame
is 5 ticks. A voice datagram then carries a bundle of consecutive frames:

```
count   1 byte, 1..8
lens    count-1 uvarints: every frame's length but the last
frames  the frames; frame k has the media index first + 5·k
```

Say bundles two frames (40 ms) per datagram and sends a lone frame after
30 ms. The caller's video datagrams, if any, may carry voice frames too
(flag 1 after their frame counter); a service reads the voice out of them
(`datagram.Voice` does both).

Rules for a service's own voice:

- Index frames by its own clock: each frame 5 ticks after the last; a frame
  not sent (DTX) still moves the clock.
- Send to the address and port the caller's datagrams come from (before the
  first: the caller's address, port 7777).
- The caller's playout buffer absorbs jitter and orders frames by index; a
  service should send frames as they are made, not in bursts.

Datagrams from the caller arrive on the service's port from the caller's
address; one service socket serves every call, told apart by that address.
A caller has one call at a time: a new `HELLO` from an address with a call
replaces it.

## The end

Either side ends the call by sending a bye and closing the connection after
a moment (300 ms, so the bye gets through). Closing alone also ends it.
A service ending a call it placed for the caller sends `STATE s=ended`
with the reason first.

## Compatibility

A service of protocol 21 closes an account request without an answer:
the app takes it for a service that keeps no accounts.

A Say of protocol 19 or 20 calling a service sends no `dial=` and is
refused with code 400. It ignores `svc=`, `code=`, `reason=` and frame
`0x14`, so it would show a refusal as a plain decline. A service must not
answer such a caller with `OK`: it would not know it is talking to a
service.

## Package gate

```go
import (
	"github.com/svanichkin/saycore/gate"
	"github.com/svanichkin/saycore/network"
)

node, _ := network.SetupTransport(network.TransportYggdrasil, false, "gateway.conf")
srv, _ := gate.Listen(gate.Config{
	Network: node,            // the service's Yggdrasil node
	Service: "phone",         // svc=
	Name:    "Phone gateway", // the name callers see
	Codec:   "amrnb",
})
for req := range srv.Requests() {
	// req.Caller (address: who), req.Dial (what), req.Codec
	if !allowed(req.Caller) {
		req.Reject(403, "not allowed")
		continue
	}
	call, err := req.Accept()
	if err != nil {
		continue // the caller gave up
	}
	go serve(call)
}

func serve(call *gate.Call) {
	call.SetState(gate.Dialing, 0, "")
	for {
		select {
		case f := <-call.Voice():  // the caller's frames: f.Index, f.Payload
		case ev := <-call.Events(): // gate.DTMF (ev.Digits), gate.Hold (ev.On)
		case <-call.Done():        // call.Err(): who ended it
			return
		}
	}
	// and every 20 ms: call.Send(frame) — empty for silence not sent
	// at the end: call.SetState(gate.Ended, code, reason); call.Hangup()
}
```

A service that charges gives `gate.Config.Accounts`, an implementation of
`gate.Accounts` (`Info`, `TopUp`, `Deposit`; a `*gate.Refusal` says no with a
code). The app's side is `account.Ask(dial, account.Request(account.TopUp,
"method", "apple", "proof", jws), timeout)`.

`gate` needs no camera, microphone or speaker and builds without cgo.

Licence: saycore is AGPL-3.0 or commercial (see the README); a service
built on `gate` falls under it.
