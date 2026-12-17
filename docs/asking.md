# Asking a node: is it there, who is it, what can it do

Before a call Say needs to know what is at an address: a contact's card or
the field «Call an address» may hold anything. This page describes what
Say asks today (protocol 24) and proposes what it should ask (protocol 25).
The call itself is `docs/protocol.md`.

## What there is today

Two questions, neither of them "who are you".

### 1. PING: does Say run here? (protocol 16)

In place of `HELLO` the asker sends one line; the node answers one line and
closes. No call begins and the line is not taken.

```
PING
PONG 3.0.5 24
```

| | |
| --- | --- |
| Request | `PING\n`, nothing else on the line |
| Answer | `PONG <Say version> <protocol>\n`, then close |
| A Say of protocol 15 or older | takes `PING` for a peer too old and answers `INCOMPATIBLE …`: an answer all the same |
| Who answers | any Say, in a call or not, in ghost mode or not |

**What the asker uses:** only that a line came within the wait. The version
and the protocol in `PONG` are read by nobody (`tcp.Probe` returns a yes or
no).

**When it is asked** (`core/app/presence.go`):

- every device in the contacts but this one, in rounds, 32 at a time;
- every 30 s, and every 5 s in the first minute after Say starts (the mesh
  is still finding routes);
- a device has 5 s to answer, 10 s in the first minute;
- not while a call is on, and not while this node is off the network;
- an address typed into «Call an address» is **not** asked: Say calls it
  straight away.

### 2. The relay's `which`: is it a phone the relay wakes?

A phone asleep answers nothing, so the relay is asked which addresses are
phones registered with it (`network/relay`, relay's `README.md`).

```
→ {"op":"which","addrs":["200:…","201:…"],"minute":…,"nonce":…}
← {"op":"ok","addrs":["201:…"]}
```

| | |
| --- | --- |
| Where | the relay's Yggdrasil address, port 7700, JSON in `cosign` frames |
| Limits | at most 256 addresses, once in 10 s an address; carries work (20 zero bits of SHA-256) |
| Answer | the addresses among those asked that it wakes |
| When | once for each device, again 15 s later if the relay did not answer; 8 s at most as a call to an unknown device begins |

### How the answers show

| Dot | Means |
| --- | --- |
| grey | not asked yet, or this device; may be called |
| green | answered `PING`, or a phone the relay wakes (green for good: a call wakes it first) |
| red | asked, did not answer, and is no such phone; its calls cannot be chosen |

### What is learnt only in a call

| What | From |
| --- | --- |
| the peer's name | its `HELLO` / `OK` (the computer's name, or `ghost`) |
| its Say version, protocol, voice codec | `HELLO` / `OK` fields |
| that it is a service, and of what kind | `svc=` in `RING` / `OK` / `DECLINED` |
| its card (names, devices) | frame `0x12` after `OK` |

## What is missing

1. **Nothing says what a node is** before a call: a person's Say, a
   service, something else.
2. **Nothing says what it can do:** video, voice only, chat, files, ghost
   mode; for a service, what to dial and what screen to show.
3. **A typed address is not asked at all.** Say rings an address nobody
   answers at, or a service as if it were a person.
4. **`PONG`'s version is thrown away.** A peer too old or too new for a call
   is found out only by `INCOMPATIBLE` at call time.
5. **A phone asleep can say nothing about itself**: the relay only knows it
   is registered.

## WHO: the specification (protocol 25)

### 1. Exchange

A connection of its own to the node's Say port, like `PING`: one line each
way, then the node closes. It rings nothing and does not take the line.

```
→  WHO <request JSON>\n
←  IAM <answer JSON>\n               the node knows WHO
←  INCOMPATIBLE <name>\t<fields>\n   a person's Say of protocol ≤ 24 (§8)
←  (closed, no line)                 a service on gate, protocol 21–24 (§8)
```

| Rule | Value |
| --- | --- |
| Encoding | UTF-8; each JSON on one line |
| Size | request ≤ 4 KiB, answer ≤ 64 KiB |
| Waits | the node reads the request within 10 s; the asker waits 5 s for the answer (10 s in Say's first minute, as `PING`) |
| Unknown keys and APIs | ignored: a newer node may add them |

### 2. Request

```json
{"name": "say-gui", "proto": 25, "min": 24, "app": "3.1.0", "lang": "ru"}
```

| Key | Type | Meaning |
| --- | --- | --- |
| `name`, `proto`, `min`, `app` | as in the answer (§3) | the asker's |
| `lang` | string | the asker's language (`ru`, `en`, `zh-Hant`…): a service gives its card in it |
| `ui` | bool | optional: `true` asks for the APIs' screens (§4.4); absent, only their revision |

All keys but `ui` are required.

### 3. Answer

```json
{
  "name": "say-terminal",
  "proto": 25,
  "min": 24,
  "app": "3.1.0",
  "api": {
    "voice": {"v": 1, "state": "busy"},
    "video": {"v": 1, "state": "off"},
    "ghost": {"v": 1, "state": "busy"},
    "files": {"v": 1, "state": "busy"},
    "chat":  {"v": 1, "state": "ready"}
  },
  "card": "BEGIN:VCARD\r\nVERSION:3.0\r\n…END:VCARD\r\n"
}
```

Five keys required, never left out (in ghost mode too); `card` only when
the node gives one:

| Key | Type | Meaning |
| --- | --- | --- |
| `name` | string | the program's code name (§3.1) |
| `proto` | int | the protocol it speaks: `WHO` and the call (`docs/protocol.md`) |
| `min` | int | the oldest protocol it talks to. A call can be had if `asker.proto ≥ min` and `proto ≥ asker.min` |
| `app` | string | the program's version: `3.1.0`, `0.4.2` |
| `api` | object | the APIs it has, each with its version and its state now (§4) |
| `card` | string, optional | its vCard (§5); absent when it gives none |

#### 3.1. `name`

Lowercase letters, digits and `-`, at most 32 characters.

| Name | Program |
| --- | --- |
| `say-gui` | Say's window on a computer (`cmd/sayapp`) |
| `say-terminal` | the terminal utility (`cmd/say`) |
| `say-ios` | iPhone and iPad |
| `say-android` | Android |
| `sipway`, `say-wallet`… | a service names its own program |

### 4. `api`

Each key is an API the node has; an API it does not have is not there.
Each value:

| Key | Type | Meaning |
| --- | --- | --- |
| `v` | int | the API's version. An API changes apart from the others: a new `wallet` is `v: 2`, and the call's protocol stays |
| `state` | string | whether it can be used now (§4.2) |
| `ui` | object | optional: the API's screens (§4.4) |

#### 4.1. The APIs

| API | What it is | How it is used |
| --- | --- | --- |
| `voice` | voice calls | `HELLO video=0` |
| `video` | video calls: the node sends its camera | `HELLO` |
| `ghost` | calls in ghost mode | `HELLO ghost=1` |
| `files` | files, sent in a call | frames `0x07`–`0x0a`, `0x15`, `0x16` |
| `chat` | messages outside a call | `docs/services-tz.md` |
| `voip` | calls to numbers through a gateway | `HELLO dial=<number>`; its numbers and rates asked of the API (`docs/services-tz.md`) |
| `wallet` | a wallet: balance, top-ups, paying gateways | `ACCOUNT …`, `WALLET …` (`docs/services-tz.md`) |
| `wake` | waking phones asleep: the relay's (§10) | the relay's `which`, `wake` |

A node that has `voip` or `wallet` is a service; its card says so too
(`KIND:org`).

#### 4.2. The states

| State | Means |
| --- | --- |
| `ready` | can be used now |
| `busy` | taken now: a call is on or ringing |
| `off` | has it, but not now: turned off, no device for it, outside its hours |
| `down` | a service's API broken, or what is behind it unreachable |

What each state means for each API:

| API | `ready` | `busy` | `off` | `down` |
| --- | --- | --- | --- | --- |
| `voice` | a call would ring | in a call or ringing: a call gets `BUSY` | microphone not given to Say; a service closed | — |
| `video` | a video call would ring | in a call or ringing | no camera, or the camera turned off | — |
| `ghost` | a call in ghost mode would ring | in a call or ringing | it takes no calls in ghost mode | — |
| `files` | a call with it can carry files | in a call with someone else | it takes no files | — |
| `chat` | takes messages now | — | turned off | the service cannot keep them |
| `voip` | would place a call | all its lines taken | outside its hours | its trunk down |
| `wallet` | answers | — | takes no requests now | its accounts unreachable |

#### 4.3. Examples

| Node | `api` |
| --- | --- |
| a person at a computer, free | `voice` `video` `ghost` `files` `chat`: all `ready` |
| a person in a call, in a terminal without a camera | `voice` `busy`, `video` `off`, `ghost` `busy`, `files` `busy`, `chat` `ready` |
| a phone gateway, all lines taken | `voice` `busy`, `ghost` `busy`, `chat` `ready`, `voip` `busy` |
| a phone gateway, its trunk down | `voice` `off`, `ghost` `off`, `chat` `ready`, `voip` `down` |
| a wallet | `chat` `ready`, `wallet` `ready` |

#### 4.4. `ui`: the API's screens

An API that needs screens of its own describes them in `ui`: a service's
dial pad, its tariffs, its settings. Say draws them with its own menu, in
every look (the window, the terminal, the system's on a Mac, iPhone,
Android, Windows, Linux), as it draws its own menus: lines, fields,
choices, switches. The APIs Say has itself (`voice`, `video`, `ghost`,
`files`, `chat`) have no `ui`: Say knows them.

The screens are asked only when needed: `WHO` with `"ui": true` (when a
service is added or opened, or its `rev` changed). Without it each API
with screens gives only `{"rev": n}`.

```json
"voip": {
  "v": 1, "state": "ready",
  "ui": {
    "rev": 3,
    "place": ["calls", "settings"],
    "start": "main",
    "screens": {
      "main": {"title": "Телефон", "items": [
        {"id": "number", "kind": "field", "name": "Номер", "format": "e164", "history": true},
        {"id": "call", "kind": "call", "name": "Позвонить", "dial": "$number", "video": false},
        {"id": "rate", "kind": "text", "name": "Цена", "value": {"op": "RATES", "args": {"dial": "$number"}, "key": "per_min"}},
        {"id": "rates", "kind": "open", "name": "Тарифы", "screen": "rates"}
      ]},
      "rates": {"title": "Тарифы", "items": [
        {"kind": "list", "value": {"op": "RATES", "key": "rates"}, "row": ["$prefix", "$per_min"]}
      ]},
      "settings": {"title": "Телефон", "items": [
        {"id": "callerid", "kind": "choice", "name": "Мой номер", "choices": [{"value": "hide", "name": "Скрыть"}, {"value": "show", "name": "Показать"}], "set": {"op": "SET", "args": {"key": "callerid", "value": "$callerid"}}}
      ]},
      "incall": {"items": [
        {"kind": "keypad", "send": "DTMF"},
        {"id": "hold", "kind": "switch", "name": "Удержание", "send": "HOLD"}
      ]}
    }
  }
}
```

| Key | Type | Meaning |
| --- | --- | --- |
| `rev` | int | the screens' revision: a new one, and Say asks for them again |
| `place` | string[] | where the API shows: `calls` (a line in the first column's calls), `contacts` (its card), `settings` (Settings → Services, its `settings` screen) |
| `start` | string | the screen its line opens |
| `screens` | object | the screens by name. Names with a meaning: `settings` (in Settings), `incall` (the call's menu while a call to it is on) |
| `title` | string | a screen's title, in the asker's `lang` |
| `items` | object[] | its lines, in order |

An item's `kind` (each is a kind of line Say's menu has):

| `kind` | Say's line | Keys |
| --- | --- | --- |
| `text` | a line that only tells | `name`, `value` |
| `field` | a field to type in | `id`, `name`, `format` (`text`, `e164`, `digits`), `history` (offer what was typed before) |
| `choice` | a line opening ticked choices | `id`, `name`, `choices` [{`value`, `name`}], `set` |
| `switch` | a line with ✓ / x | `id`, `name`, `set` or `send` |
| `open` | a line opening another screen | `name`, `screen` |
| `list` | lines from an answer | `value` (an array), `row` (what each line shows) |
| `button` | a line that does something | `name`, `do` |
| `call` | the call line (📞) | `name`, `dial`, `video` |
| `keypad` | the digits, in a call | `send` |

Values:

| Form | Means |
| --- | --- |
| `"…"` | the text as is |
| `"$id"` | what the item `id` holds now (a field typed, a choice made); in a `list` row, the row's key |
| `{"op": …, "args": {…}, "key": …}` | asked of the API: a request line `<API> <op> args…` (`docs/services-tz.md`), the answer's `key` |

Doing:

| Key | Does |
| --- | --- |
| `set`, `do` | a request to the API: `{"op": …, "args": {…}}`; its answer refreshes the screen |
| `send` | a service message in the call (frame `0x14`): `DTMF d=…`, `HOLD on=1/0` |
| `dial` | the call: `HELLO dial=<value>`, a voice call unless `video` is true |

A screen may hold at most 64 items; all of `ui` must fit the answer's
64 KiB, pictures excepted (none: icons are the card's).

### 5. `card`

The node's vCard 3.0 as text, at most 32 KiB (as a card in a call).

| Node | Card |
| --- | --- |
| a person | its own card (the one marked its own in its contacts): names, picture, its devices' Say addresses; the same as it sends in a call (frame `0x12`) |
| a service | `KIND:org`, `FN` (its name, in the asker's `lang`), `ORG`, `NOTE` (a line about it), `LOGO` (its icon), `X-SAY-SERVICE:<its API: voip, wallet…>`, its Say address |

`card` is left out:

- in ghost mode;
- for a person with no card of its own;
- for a person, to an address not in its contacts: in a call a person's
  card goes only once the call is answered, and `WHO` rings nothing.

### 6. What Say does with the answer

| By | Say |
| --- | --- |
| `proto`, `min` | whether a call can be had; if not, which side to update, and no ringing |
| `name`, `app` | shown on the device («Say 3.1.0, terminal»), and in update messages |
| `card` | a person: name and picture before the call, «Add contact» if not in the book; a service (`KIND:org`): «Add service» with its card; none: the address alone |
| `api.voice`, `api.video`, `api.ghost` | the call buttons: `ready` shown and pressed; `busy` shown, «in a call»; `off`, `down` and absent not shown |
| `api.chat` | «Write» shown when `ready` |
| `api.voip`, `api.wallet` | the service's screens (`docs/services-tz.md`) |
| `api.voice` | the dot in the list (§9) |

### 7. Who gets what

| Asker | Gets |
| --- | --- |
| an address in the node's contacts | everything |
| any other address | everything but a person's `card` |
| anyone, the node in ghost mode | everything but `card` |

### 8. Older nodes

| Node | Gets | Reads as |
| --- | --- | --- |
| a person's Say, protocol 16–24 | `INCOMPATIBLE <name>\t<fields>` | `name: "say"`; `proto`, `min`, `app` from the fields; `api`: `voice`, `video`, `ghost` (`v: 1`, `ready`: not known better), `files` if `proto` ≥ 24 (no `card`) |
| a service on `gate`, protocol 21–24 | the connection closes, no line | then `PING`: `PONG <app> <proto>` → `name: "say-service"`, `api: {"voice": {"v": 1, "state": "ready"}}`; what it is comes in a call's `RING` (`svc=`). No `PONG`: nothing there |
| nothing, or not Say | no connection, no line, no `PONG` | not there |

### 9. When Say asks

| When | Then |
| --- | --- |
| An address is typed or pasted into «Call an address», or a `say://` link opens | before the call buttons show (§6) |
| A device is added to a contact | the same check |
| A contact is opened | the states, for its dots |
| Once a day for each device in the contacts, and when its `PONG` shows a new version | the answer kept with the device |

Presence rounds stay `PING`, every 30 s to every device. `PONG`'s version is
now kept: a change makes Say ask `WHO`.

| Dot | `api.voice` |
| --- | --- |
| grey | not asked yet, or this device; may be called |
| green | `ready`, or a phone the relay wakes |
| yellow | `busy` |
| red | no answer (and no phone to wake), `off` or `down` |

### 10. Phones asleep: the relay is a node too

A phone whose Say is asleep answers nothing, `WHO` included. Only the relay
knows of it: a phone registered for pushes.

**Today** (`api/app.go` `useDial`, `core/calls.go`): the caller asks the
relay to wake the phone (`wake`, the relay retried every 1 s for up to
25 s) and, at the same time, dials it blindly: a full `HELLO` again and
again, 1 s, 2 s, then every 3 s, for up to 45 s, until the phone's Say is
up and answers `RING`. Nothing is known of the phone before it rings.

**Proposed:** the relay answers `WHO` like any node, and the caller knocks
with `WHO`, not with calls.

#### 10.1. The relay's IAM

The relay answers `WHO` on its own port (7700): a first line beginning
`WHO ` is answered with `IAM` and closed; anything else is its protocol as
today (JSON in `cosign` frames). The two do not mix: a `cosign` frame begins with
the byte 0 or 1, `WHO` with `W`.

```
IAM {"name":"say-relay","proto":25,"min":25,"app":"1.4.0","api":{"wake":{"v":1,"state":"ready"}},"card":"BEGIN:VCARD…KIND:org…FN:Say relay…X-SAY-SERVICE:wake…"}
```

| API | What it is | `ready` | `busy` | `off` | `down` |
| --- | --- | --- | --- | --- | --- |
| `wake` | waking phones: `register`, `unregister`, `which`, `wake` (relay's `README.md`) | wakes | — | takes no wakes now | Apple's or Google's push unreachable, or no push keys |

`wake` joins §4.1's table. A Say that finds the relay's `wake` not `ready`
does not wait on a wake: a phone asleep is red at once.

#### 10.2. A call to a phone asleep

| Step | Caller | Gets |
| --- | --- | --- |
| 1 | `WHO` to the phone's address | nothing within the wait |
| 2 | `which` to the relay (§2 of today) | the address is a phone it wakes; else: not there, red, stop |
| 3 | `wake` to the relay | the push is sent |
| 4 | `WHO` to the phone again and again: 1 s, 2 s, then every 3 s, for up to 45 s | `IAM` as soon as its Say is up |
| 5 | reads the `IAM`: versions (`proto`, `min`), `api.voice` / `api.video` / `api.ghost` | the call it can have; versions that do not fit: say so, and do not call |
| 6 | `HELLO`, with what step 5 allows | `RING`, then `OK` or `DECLINED`, as any call |

- **Knocking is `WHO`, not `HELLO`:** a knock asks, it does not ring and does
  not take the line. The call goes once, to a Say known to be up, of a
  version that fits, with the right kind of call.
- **On an iPhone the push itself shows the incoming call** (Apple wants a
  VoIP push reported to CallKit at once): the phone rings from step 3, while
  its Say starts. If step 5 finds the versions do not fit, the caller tells
  its user and gives up: the phone shows a missed call. This is as today.
- **A person's several devices:** steps 1–6 for each phone asleep, the
  others called as they answer `WHO`; the first to answer the call is the
  call (`DialAll`, as today).

### 11. A phone's registration with the relay

The relay wakes only phones that told it where their pushes go. This is
how a phone does it.

#### 11.1. Today (`api.RegisterPush`, `network/relay`, relay's `server.go`)

| Step | What |
| --- | --- |
| 1. The token | Apple (PushKit, VoIP push) or Google (FCM) gives the app a push token |
| 2. When | iPhone: at each start, on each return to the foreground (not twice in 10 s with the same token), and when PushKit gives a new token. Android: when FCM gives the token, once the core is ready |
| 3. The request | to the relay's address, port 7700, JSON in `cosign` frames: `{"op":"register","platform":"apns"|"fcm","token":"…","sandbox":false}` (`sandbox`: APNs' development server, a debug build) |
| 4. Who registers | the stream's address is the phone's: Yggdrasil proves it. The token is kept under that address; nothing else identifies the phone |
| 5. The answer | `{"op":"ok"}`, or `{"op":"error","error":"bad registration"}` (a platform not `apns`/`fcm`, an empty token, a token over 512 bytes) |
| 6. Retries | no answer, or an error: again every 5 s (each try waits 20 s), until taken, the node stops, or another registration replaces it. Settings → Diagnostics shows how it goes |
| 7. Kept | in `/data/devices.json`: the record's name `sha256("id|" address)`, its platform and token sealed with `sha256("key|" address)`. The volume alone tells nothing of who is registered |
| 8. Forgotten | `{"op":"unregister"}` (the user turned pushes off); or Apple answers a push 410 / `BadDeviceToken` / `Unregistered`, Google `UNREGISTERED`: the token is dead |

#### 11.2. With WHO

The same, with two things before and one after:

| Step | What |
| --- | --- |
| 0. Which relay | the app asks the relay `WHO` first. `api.wake` `ready`: register. `off` or `down`: register all the same (it keeps the token for when it is back), and Settings → Diagnostics says the relay does not wake now |
| 1–8 | as today |
| 9. Check | the phone may ask the relay `which` about its own address: registered or not, shown in Settings → Diagnostics |

The registration carries nothing of the phone but its token: who the phone
is, it answers itself, by `WHO`, once woken (§10.2).
