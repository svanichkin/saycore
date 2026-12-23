# saycore

The core of [Say](https://github.com/svanichkin/say), a voice and video call
app with no server in between, as a Go library with no screen of its own.
Every Say carries its own [Yggdrasil](https://yggdrasil-network.github.io/)
node (via [ygg](https://github.com/svanichkin/ygg)): the address is made from
the key, every call is end-to-end encrypted, and it goes straight between the
two machines whenever the network allows.

Say's window, its terminal, the tray on macOS and the iPhone, iPad and
Android apps are all drawn around this core, through one package: `api`.
Anything else can be too.

## What is in it

- **The node and the calls**: the Yggdrasil node, calls in and out, NAT hole
  punching for a direct link, ringing, redialling, waking a phone through a
  push relay, ghost mode (a call that gives the other side nothing but the
  address).
- **Media**: the camera and the microphone, the video codec
  ([Babe](https://github.com/svanichkin/Babe): pixels, or text cells for a
  terminal), the voice (AMR-NB, Opus, G.722) with the system's echo
  cancellation, a send rate that follows the path.
- **Chat and files** during a call: a file offered is taken or declined, and either side can stop it.
- **Contacts**: the system's address book or a folder of vCards, the
  calls made to them (`core/app`).
- **What a screen needs to draw a call**: the figures under the views, the
  ping, the pictures of both sides. How it looks is the app's.

It has no interface of its own and knows none: no menus, no words, no
sounds. An app builds them on the data `api` gives (Say's are in Say:
its menus, their words in 40 languages, its rings).

## Packages

| Package | What it is |
| --- | --- |
| `api` | The one door: settings, start, the address book's data, calls, chat, video, colours. Plain types where a phone binds it, so `gomobile` binds it as is. |
| `core/...` | Calls, the data an app shows (`core/app`: the address book, the calls made to it, the diagnostics), chat, call state, the screen's contract. |
| `network/...` | The node, the transport, the handshake and control (`tcp`), the media (`udp`) and its datagrams' format (`datagram`), the push relay. |
| `gate` | The service side of a call: a program that answers Say calls (a gateway to the phone network, a voice menu). No devices, no cgo. |
| `codec` | The video frames: cells and pixels. |
| `device` | Camera, microphone, speaker. |
| `contacts` | The address book. |
| `face`, `ghost`, `snow` | Faces for ghost mode, ghost voices and covers, the snow where video is lost. |
| `mediactrl`, `conf`, `logs`, `dbg` | Media switches, the configuration's lock, logs. |
| `third_party/malgo` | A copy of [malgo](https://github.com/gen2brain/malgo) with a C-only audio callback and Windows' communications streams (see its README). |

A screen (window, terminal, phone) imports `api` alone; nothing in the core
imports a screen. `scripts/check.sh` keeps it so.

## Using it

```go
import "github.com/svanichkin/saycore/api"

err := api.Configure(&api.Settings{
	Key:        "say.conf", // the node's key: the address is for good
	Version:    "my-app 1.0",
	AudioCodec: "amrnb",
	Microphone: true,
	VideoCodec: "smooth",
	Menu:       "say.conf", // the settings beside it (the contacts', the network's)
})
api.SetScreen(myScreen) // where calls are shown (api.Screen)
app, _ := api.StartApp("Phone", redraw) // the data: the address book, the calls
api.Start()             // the node
defer api.Stop()
api.WaitOnline(ctx, 30*time.Second)
fmt.Println("my address:", api.Address())
api.ListenOn(myEvents, port) // calls coming in: Ringing, then api.Answer
```

A call out: `api.CallAddress(addr, way, ghost)`; hanging up: `api.HangUp()`.
Where a call made is (`api.Dialing`: the step, the try, the reason), the files in
the chat (`Message.File`: bytes, speed, state) and the figures under the views
(`api.FiguresOf`) come as data: the words are the app's.

The core makes no sounds and says no words: a call made to the book tells
its steps (`core/app`'s `Events`: dialling, each step as `api.Dialing`, its
end and `api.NotTaken`) and the app rings as it likes; a call coming in
rings in the app too (`Events.Ringing`).
The pictures: `api.WatchSelf`, `api.WatchPeer`; the chat: `api.WatchChat`,
`api.ChatSend`. See `go doc ./api` for the rest.

For phones it is bound with gomobile (or ebitenmobile):

```sh
gomobile bind -tags nobignum -target ios ./api
gomobile bind -tags nobignum -target android ./api
```

## Services

A program can answer Say calls instead of a person: a gateway to the
telephone network, say. The caller asks for something in its handshake (a
number), the service accepts or refuses and tells it how the call goes;
voice is Say's own. The protocol is [docs/services.md](docs/services.md);
package `gate` is its service side in Go. A service that charges keeps an
account per caller address (protocol 22, package `network/account`): the app
asks for the balance, tops it up with a proof of payment of any method the
service takes (an App Store receipt, a Google Play token, a crypto transfer)
or asks where to pay; the service checks the proofs itself (`gate.Accounts`).

```go
srv, _ := gate.Listen(gate.Config{Network: node, Service: "phone", Codec: "amrnb"})
for req := range srv.Requests() {
	call, _ := req.Accept() // req.Caller: who, req.Dial: what
	…                       // call.Voice(), call.Send(frame), call.SetState(…)
}
```

## Building

- Go 1.27 and a C compiler (cgo: the sound, the camera).
- The build tag `nobignum` (the push relay's cryptography); without it the
  relay is a stub.
- The push relay's address comes from the app (`api.Settings.PushRelay`,
  sealed with `PushKey`, as Say's part of the push keys), or from
  `SAY_RELAY`; with neither there is no relay: none is asked, no phone is
  woken, and `api.HasRelay()` says so to the screens.
- macOS, Windows, Linux, the BSDs, Plan 9, iOS,
  Android.

```sh
bash scripts/check.sh   # gofmt, vet, tests, the boundary, other systems
```

The push keys' part of an official build is not here: the app seals it in
and gives it through `api.Settings.PushPart` and `PushKey`.

## Compatibility

What goes over the network (the handshake, control frames, the video and the
voice) has a protocol version, `ProtocolVersion` in `network/tcp/hello.go`,
with its history beside it. A change to it is a new version. Peers older
than `MinProtocolVersion` are refused (24: a file in the chat is offered
first and goes only once the peer takes it, and either side can stop it;
a peer of 23 would send its files unasked). Nobody is told whether Say runs
at an address (25): a connection that is not a call gets no answer.

## License

Copyright (c) 2025–2026 s.vanichkin

saycore is dual-licensed:

- **AGPL-3.0-only** ([LICENSE](LICENSE)): free to use, change and distribute.
  If you distribute a program with saycore in it, or let people use a changed
  saycore over a network, you must offer them the source of the whole program
  under the AGPL.
- **Commercial licence** ([COMMERCIAL.md](COMMERCIAL.md)) for closed-source
  products: s.vanichkin@me.com.
