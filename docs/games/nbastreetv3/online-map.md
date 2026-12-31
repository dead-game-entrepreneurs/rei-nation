# NBA Street V3 online protocol

The addresses below refer to the US PS2 executable `SLUS_211.26` (`SLUS-21126`).
They come from static analysis of the executable, the IOP modules in
`MODULES.VIV` and the ActionScript constant pools in `ONLINE.VIV`. In the tables,
**read** means taken from code or data, **live** seen in PCSX2, **inferred** guessed
from code shape and the NASCAR 04 adapter, and **open** still unknown.

The game uses the same DirtySock Aries lobby library as NASCAR Thunder 2004, with
two main differences. Courts hold **games**, created and joined with their own
commands, and `+ses` carries one numbered set of fields per player.

## Status

"Two PCSX2" means two PCSX2 copies in Sockets mode on one PC, both with the
[patch](#crash-or-freeze-at-match-start). These were tested on the current server layout:
sign-in, records, new ballers and personas, World Challenge games, the contest on court 41,
court passwords, chat, Messenger messages, leaderboards, Player Feedback, Edit Account, removing
a player, pausing, quitting, lost connections, Rep and Street Points. The rest was
tested on the same adapter before it moved there.

| Feature | Status |
| --- | --- |
| Accounts, personas, ballers, court creator, Terms and Conditions | ✅ PCSX2 |
| News page | ✅ PCSX2: opens, and R1 and L1 change the page, see [Web pages](#web-pages) |
| Courts, chat, challenges, View Challenges, Best Match, Play Now | ✅ two PCSX2 |
| World Challenge, NBA Challenge, Exhibition | ✅ two PCSX2: full games, result saved once, both players back in the lobby |
| Dunk contest | ✅ two PCSX2: World Challenge contests, which count as Exhibition, and an Exhibition contest |
| Records, stats screens, leaderboards | ✅ two PCSX2 |
| Pausing a match | ✅ two PCSX2, with the ball and after Resume from either player |
| Forfeits, Rep and Street Points | ✅ two PCSX2. The amounts are our own, see [Rep and Street Points](#rep-and-street-points) |
| Messenger: requests, blocks, messages, challenges | ✅ two PCSX2. 🧪 Voice chat invites |
| Court passwords, Player Feedback | ✅ two PCSX2 |
| Removing a player from a court | ✅ two PCSX2, with the patch only, see [Boot from room](#boot-from-room). The disc never offers it on its own |
| Edit Account | ✅ PCSX2 |
| Account recovery | 🧪 automated tests. ✅ PCSX2: the error shown without mail settings |
| Friends' presence from other titles | 🧪 automated tests |
| Relay for match and voice packets | ✅ match packets between two PCSX2 on one PC. 🧪 Voice, and two separate networks |
| `REI_NATION_RELAY=off` | 🧪 automated tests |
| Tournaments, roster updates, online trophies | Not in the retail game, see [Unused online code](#unused-online-code) |
| Physical consoles | Not yet tested |

## Adapter

| Port | Use |
| --- | --- |
| TCP 21000 | Aries directory and lobby |
| TCP 21001 | The same over SSL 2.0, which the client tries first. Both ports accept either and route on the first byte |
| TCP 21080 | News, terms, privacy and FAQ pages over HTTP |
| TCP and UDP 21002 | ProtoMangle, and the relay for match and voice packets |
| TCP 21003 | [Messenger](#messenger) |

Point `ps2nbastreet05.ea.com` at the server, as in
[configs/nbastreetv3.dns.yaml](../../../configs/nbastreetv3.dns.yaml), and keep DNAS
routing as for the other titles. The config document (`news NAME=7`) names every
other address, so the game does not use `demangler.ea.com`.

Ballers, courts, teams, trick books and saved settings are kept as text in
`player_stats` under `baller`, `court`, `teams`, `trickbook` and `settings`, next to
the [match totals](#match-reports-and-records). Games and courts are held in memory.
A command the adapter does not know is logged by name and gets no reply.

### Login details

- `onln` is a keepalive (`0x342408`). The create-account menus send it and drop the
  lobby after about 30 seconds without a reply.
- The client sends `auth` straight after `acct`, then `cper` and `pers`.
- After `pers` it sends `gpro PERS=<own persona>` and an empty `usld`, and waits for
  both. `usld` (`0x4e4190`) returns up to 1001 bytes that `ussv` saved.
- With no baller stored it opens the baller screen, which sends `cbal`.
- Edit My Account first sends `user NAME=<account>` (`0x4de680`), usually before `pers`,
  and fills its form from `NAME`, `MAIL` and `SPAM` in the reply (`0x4ddde8`, `0x34cf5c`).
  Every other menu sends `user` with `PERS`. The adapter answers `NAME` only for the account
  signed in on that connection. `SPAM` is two letters, `Y` or `N`: mail from EA, then from its
  partners (`0x34d00c`). They are kept as `eaMailFlag` and `thirdPartyMailFlag` in the shared
  account profile, which GoldenEye's account screen also uses.
- `edit` (`0x34dfd4`) sends `NAME`, `PASS`, `CHNG`, `MAIL` and `SPAM`. The form has
  no box for the current password: `PASS` is the one used to sign in and `CHNG` is the one typed.
  Both are plain text, because the disc encodes passwords only in `auth`, `acct` and `pass`
  (`0x4d7778`).
- `lost` (`0x4de1c0`) sends `MAIL` for a forgotten name or `NAME` for a forgotten password.
  Recovery needs the server's mail settings and otherwise answers `lostneml`.

### Web pages

News, Terms and Conditions and the other text pages open the same screen (`offer`), which
parses the page as a WebOffer script (`0x4ee230`): a `%{ CMD=... %}` block of under 1024
bytes with key=value lines. For `CMD=news` the text is everything after `%}`, up to the
next `%{`. The screen closes at once on a page without such a block. The adapter first sent
the news as plain text, so NEWS loaded and then returned to the menu.

The screen shows as much text as fits its box, and R1 and L1 change the page. It takes up to
1500 characters at a time (`0x2f1128`) and finds the next page by the last 64 characters
shown, so a page must not repeat a passage that long.

Only EA's shared menu (`mysetmnu`) has a FAQ entry, and no menu that players reach in this
game leads to it. The News page therefore carries the same help on Rep, Street Points,
quitting and pausing.

### Games

`gsea` gets a `COUNT` reply and one `+gam` per game. `+gam` and `+agm` insert or
update a game by `IDENT` when the body has `NAME`, and delete it otherwise
(`0x4d98c0`). `gcre`, `gjoi` and `gqwk` replies are parsed as a game record
(`0x4da048`): `IDENT`, `NAME` (36 bytes), `SELF`, `HOST`, `PARAMS` (260), `ROOM`,
`CUSTFLAGS`, `SYSFLAGS`, `COUNT`, `MINSIZE`, `MAXSIZE`, `NUMPART`, `SEED`, `WHEN`,
`AUTH`, then per player `OPIDn`, `OPPOn`, `ADDRn`, `LADDRn`, `MADDRn`, `OPPARTn`,
`OPPARAMn` (36), `OPFLAGn`, per part `PARTSIZEn` and `PARTPARAMSn`, and `SESS`
(default `%s-%s-%08x`). `+mgm` and `+ses` are passed to the menus as the `game` and
`play` events (`0x4d86e8`). The `move` and `room` replies are read for `NAME`.

The client keeps two game lists. `+gam` fills the search results that World Challenges
uses. `+agm` has the same fields and fills the current room's list, which View Challenges
reads inside a court (`0x2776d4`, `0x4d9920`). The client clears it on every room change.
Both drop a game when the record has no `NAME`.

To enter a match, each client sends `sele` and closes its lobby socket, sometimes seconds
before the other. The adapter tells nobody, because an empty `+mgm` makes a client still in
the lobby show "The game session has been cancelled" and drop out.

### Chat

`mesg` carries `TEXT` and `ATTR`, plus `PRIV=<persona>` for a private message.
Recipients get `+msg` with `N` (sender), `T` (text) and `F` (flags). Flag fields
are letters, one per set bit, from `@ABCDEFGHIJKLMNOPQRSTUVWXYZ0123` (`0x4e2360`).
The menus treat `+msg` as private when bit 16 (`P`) is set and as a broadcast when
bit 2 (`B`) is set (`0x4d876c`). Private messages with bit 30 (`3`) are match
commands rather than chat (`0x2d8c90`): `requesthome`, `requestneutral`,
`requestaway`, `setawayteam`, `cancelawayteam`, `setclientplayers`,
`cancelclientplayers`, `gotonextscreen`, `gotoplayerscreen`, `clientLoadFinished`
and `bootCommand`. The client sends these with `ATTR=N3`, so the server must relay
private messages for two players to start a match.

Chat in a challenge lobby is also private, with bit 29 (`2`). The disc sends one copy to
every player, itself included (`0x2dac70`), and prints its own line without waiting for
the server, so the adapter drops the copy to the sender. Commands to oneself are still
delivered, and so is court chat, which the disc doesn't print itself (`0x329c30`).

A private message between two players with a block answers `mesgimst`, as for a player who is
not signed in. Players in the same game are exempt, because the clients set the match up with
these messages. The disc shows nothing for that answer to a challenge, so the adapter answers a
refused challenge with the disc's own `ignore` command (`0x2d99c0`). In PCSX2 the blocker saw no
prompt, and the challenger's court chat got "Server <name> has ignored your challenge request.".
The Challenge Lobby covers that chat and stays empty itself, so the challenger reads the line only
after minimizing the lobby with R1 or leaving it. A court still announces a blocked player's public
challenge, and its player list still offers Challenge.

### Court passwords

`room` carries `PASS` when the creator types one (`0x2dfa68`). In `+rom`, bit 16 of `F` (the
letter `P`) marks the court as private. The disc stores "No" for such a court and "Yes"
otherwise (`0x4d8aa0`), and the menus read that as `room_N_pub` (`0x2e00e0`). The court list
then opens `room_pw`, which sends `move` with `IDENT` and `PASS` (`0x2deb98`). Status `pass`
shows "Invalid Password." (`0x27e0d8`). The menus send no password when a player returns to
their own court (`roomCreator=1`), so the adapter lets the creator in without one.

Retail's rule for challenges made inside a private court is unknown. The adapter shows them
only to players in that court, the court's creator, and anyone a
player in the challenge has sent a private message, which is how Messenger challenges a friend. The invited friend gets `+gam` before
the message. Others get `gjoipass`, and Best Match and Play Now skip the game.

### Baller and profile replies

Commands sent through `0x2de4e8` (`cbal`, `ccrt`, `ctbk`, `ctms`, `gbal`, `gcre`,
`gcrt`, `gdel`, `gjoi`, `glea`, `gpro`, `gqwk`, `gset`, `gsta`, `kick`, `move`,
`room`) carry a timeout, and the lobby disconnects when no reply comes. The
`gpro` handler used on lobby entry (`0x2e5380`) and the `cbal` handler (`0x2e68d0`)
parse the same body (`0x2e52d0`). It holds `STAT` (an `l*` long array), the baller
(`BVER`, `RECIPE`, `BDATA` with format `32s32s32s16s64s64sl*`, and `BLOCK`), an
optional `COURT` (`64s32s32s32s32s8sbaw*` with `CVER` and `CLOCK`) and `TEAMS`
(`lllllllllllw*`). The baller is ignored unless `BVER` matches the client's
version, and with no baller the lobby asks for a new one. `gbal` (`0x2e5058`)
reads the baller fields only. A missing field decodes as zeros (`0x4e3a58`). The
adapter stores the `cbal` lines and returns them unchanged. Each upload may hold up to
20 KiB, so that a profile with a baller, a court and teams fits in one 64 KiB frame.

## Where the code lives

| Piece | Location | Notes |
| --- | --- | --- |
| Lobby client (LobbyApi) | EE `0x4d7000`–`0x4dc000` | `@tic`/`@dir`, login, `+xxx` decoders, challenge state machine. |
| Aries send | EE `0x4d4f28` | `(ref, tag, subtag, body, len)`. Higher-level send with key/value body is `0x4d76e0`. |
| Stored reply lookup | EE `0x4d7628` | Returns the cached reply for `user`/`acct`, `pers`, `room`, `conf`, `autd`, `perd`, `self`, `serv`. |
| UI bridge (easoApt) | EE `0x2d0000`–`0x346000` | Native methods behind `EASO_LOBBY`, `EASO_MATCHUP`, `EASO_LOGIN`, `EASO_BUDDY`, `EASO_TOURNEY` and others. Game commands go out through `0x2de4e8`, which ends in `0x4d76e0`. |
| Messenger client | EE `0x4e4000`–`0x4fa000` | Upper-case Messenger commands, as in NASCAR. |
| Tourney client | EE `0x4eb298`–`0x4ec100` | `#`-prefixed commands on their own Aries connection. |
| Network stack | IOP `drtysckF.irx` in `MODULES.VIV` | RefPack-compressed. EE calls it through an RPC wrapper at `0x4d2ef0` with `(module, function)` tags such as `('gmut','conn')`, `('mngl', ...)`, `('http', ...)`. |
| Menus | `ONLINE.VIV` → `easn/**.big` | APT movies plus `.const` pools. The `.o` files are geometry, not code. |

## Startup and login

| Stage | Client behavior | Status |
| --- | --- | --- |
| DNS | Resolves `ps2nbastreet05.ea.com`. The server list string is `NBASTREET PS2,*ps2nbastreet05.ea.com,21000,false,prod`. | Read |
| DNAS | Separate EASO_ISP path (`DnasStart`, `DnasConnect`). A `DNASSKIP` parameter exists, but nothing has been traced to it. | Read / open |
| Secure entry | The server list host starts with `*`. LobbyApi strips it (`0x4d7ddc`). When no Aries crypt state exists yet, it connects to **port + 1 (TCP 21001)** and enables the secure flag (`0x4d7e78`–`0x4d7e90`). Otherwise it connects to the listed port. | Live |
| Directory | Sends `@tic` with `RC4+MD5-V2` (`0x4d812c`), then `@dir` (`0x4d8144`). | Read |
| `@dir` reply | Reads `DIRECT`, `ADDR`, `PORT`, `SESS`, `MASK`, and `DOWN` on failure (`0x4d81a0`–`0x4d82a4`). Reconnects to `ADDR:PORT`. | Read |
| Encryption | The secure entry is the SSL 2.0 handshake GoldenEye uses, and it accepts the certificate `internal/protocol/ssl2` generates. The client sends `@tic` and `@dir` there, then reconnects to TCP 21000 in plaintext. | Live |
| Lobby hello | Sends `addr` with `ADDR` and `PORT` (`0x4d8360`), then `skey` with `SKEY` (`0x4d83a0`). | Read |
| Config | After `skey`, sends `news NAME=7` (`0x4d83e8`). The reply subtag must be `new7`. Its body (up to 0x804 bytes) is cached as the `conf` record (`0x4d6d98`), and the lobby only reaches the `conn` state afterwards. | Read |
| Account | `auth` with `NAME`, `PASS`, `MID`, `MAC`, `TOS` (`0x4dcd4c`–`0x4dcddc`). Reads `CDEV` and `PROMO_TEXT` from `conf` there. `acct` with `NAME`, `PASS`, `MAIL`, `BORN`, `GEND`, `SPAM`, `ALTS`, `MID`, `MAC`. | Live |
| Persona | `cper`, `dper`, `pers` with `PERS`, plus `PERSONAS` and `CPAT` from the account reply. The disc keeps the first four names of `PERSONAS`, up to 31 characters each. It ends the list at a closing quote and splits it at commas before it decodes `%xx` (`0x4e3390`), so the adapter sends commas, quotes, spaces and percent signs as `%xx`. In names it sends, the disc escapes `=`, `:`, `"`, `%` and `^` the same way (`0x4e25b8`). | Read |
| Keepalive | `~png` on the lobby socket. | Read |

Some names from other titles don't show correctly in a court. The disc passes the player list to its
menu as `roomUser0=<name>&...` without escaping (`0x27ac78`, `0x3d13f0`). The menu then splits each
pair at the last `=` and decodes `+` and `%xx` (`0x422f7c`, `0x422d68`). In PCSX2 the row and
card of `-=[Ace]=-` were blank or kept the previous player's name. By the same code, a name with `&` is
cut off there and `+` shows as a space. The adapter doesn't work around this: a name escaped twice
would show, but would no longer match the one the disc looks up. Select Persona, the lobby and
Messenger sign-in work with `-=[Ace]=-`, and `A,B` shows correctly in a court.

### `news NAME=7` config keys

The game reads these keys from the cached `conf` body. The defaults come from the
code at `0x341340`. Missing keys fall back to those defaults.

| Key | Default | Use |
| --- | --- | --- |
| `BUDDY_SERVER`, `BUDDY_PORT` | none | Messenger address. NASCAR uses `BUDDY_URL` in document 0 instead. |
| `MANG`, `MANGP` | `demangler.ea.com`, 3658 | ProtoMangle server. |
| `CURL`, `CROM` | empty | Not traced. |
| `NEWS_URL` | `http://easo.ea.com/easo/cso05/html/fifa05/news/en.txt` | Online news over HTTP. |
| `FAQ_URL`, `TOS_URL`, `PRIVACY_URL`, `FNC_URL`, `ROSTER_URL`, `ROSTER_VER` | mixed | Web content and roster updates over HTTP. |
| `TSTT`, `MNGT`, `CONNT`, `LFREQ`, `RFREQ`, `KEYPT`, `CHATN`, `XBOX_DELAY` | 30, 30, 30, 30, 30, 20, 40, 1000 | Timeouts and frequencies. |
| `MAX_PAUSE` | 0 | Pauses per player and match (`0x2eb4e8`), see [Pausing](#pausing). The adapter sends 3. |
| `STARTING_REP` | 0 | Rep of a new baller (`0x2e64dc`). The adapter sends 100. |
| `NBA_DRONE_THRESHOLD_REP`, `ALL_NBA_DRONE_THRESHOLD_REP`, `LEGEND_DRONE_THRESHOLD_REP` | 1000, 1500, 2000 | Rep of the host at which the computer teammates get better (`0x2e8030`). |
| `MEDIUM_DIFFICULTY_THRESHOLD_REP`, `HARD_DIFFICULTY_THRESHOLD_REP` | 500, 800 | Rep of the host at which the difficulty rises (`0x2e8078`). |
| `PROMO_TEXT`, `PROMO_COLOR`, `PROMO_LEN`, `WEB_OFFER`, `WEB_OFFER_DATE`, `NEWS_DATE`, `TICKER_SPEED`, `FANTASY`, `FANTASYON` | none | UI text and toggles. |

## Lobby, rooms and games

| Stage | Client behavior | Status |
| --- | --- | --- |
| Subscribe | `sele ROOMS=1 MYGAME=1 USERS=1 GAMES=1 ASYNC=1` (`0x2dd81c`). NASCAR uses `ROOMS=1 USERS=1 RANKS=1 MESGS=1`. Reply fields `MORE`, `SLOTS`, `STATS`. | Read |
| Remove a player | `kick PERS=<persona>` (`0x2e001c`) from the "BOOT FROM ROOM" row, which the disc never shows without the [patch](#boot-from-room). The server answers `kickauth` to anyone but the player who made the court, and sends the removed player a `+who` without a room, which shows "You have been booted from the room." (`0x4d8804`, `0x2db888`). They can come back unless the court has a password. | Read / 🧪 |
| Room browser | `room`, `move`, `+rom`, `+usr`, `+who`, `+pop`. Password rooms are described under [Court passwords](#court-passwords). Rooms are named `City.Court`. `D` in `+rom` (`DESC` in `room`) is a court number the client turns into a name (`0x2e0240`): 25 is a player-made court named `@City.Persona`, 29, 41 and 49 are dunk contests, and blank reads as 0. `General.General` is a shared room the lists hide. The `BEGI.`, `ELIT.` and `HEAD.` prefixes belong to an EASO screen this lobby does not use. `R` in `+who` and `+usr` is the room number (`0x4da7b4`). | Read |
| Async pushes | `+agm`, `+bud`, `+gam`, `+mgm`, `+msg`, `+nfo`, `+onl`, `+pas`, `+rnk`, `+ses`, `+snp`, `+sst`, `+usm`, `+usr`, `+uss`, `+ust`, `+who`. NASCAR handles only a subset. | Read |
| Game create | `gcre` from `EASO_MATCHUP.CreateRoom`. The builder at `0x2e1d00` uses `NAME`, `MINSIZE`, `MAXSIZE`, `CUSTFLAGS`, `SYSFLAGS`, `PARAMS`, `USERPARAMS`. `PARAMS` is six 16-byte texts, then hex numbers. Number 12 is the game type, 13 the mode, 15 marks a player-made court and 16 is the court. | Live |
| Game join/leave | `gjoi` with `NAME`, `USERFLAGS`, `USERPARAMS`. `glea` with `NAME`. `gdel` with `NAME`, `FORCE`. `gset` with `USERFLAGS`. | Read |
| First game packet | `gcre` and `gjoi` set `waitingForFirstGamePacket` (EE object `+0x1044`, read at `0x279310`). Only a `+mgm` with `NAME` clears it (`0x2db814`), so the host and the joining player each need one after their reply. | Live |
| Challenge lists | Filters at `0x2e1258`, `0x2e1308` and `0x2e1498` skip games with `ROOM` 0, full games, and games whose court in `PARAMS` differs from the room's. | Read |
| Start | `gsta` with `NAME`. | Read |
| Game modes | NBA Challenge and Exhibition are chosen on the create screen of any normal court. Dunk contests start only on courts 29, 41 and 49 (`0x2e0398`), so the server lists all three. | Live |
| Quick match | `gqwk` with `SIZE` and `OPTIMATCH`. Best Match sets it to 1 and adds `GAMEMODE`, `GAMETYPE` and `HEADSET` (`0x2e3e70`). The server matches the first two against hex numbers 12 and 13 of `PARAMS`. Play Now sends 0 and is labelled "NBA Challenges only" (`0x2e3dc8`), so it joins only type 0, mode 1. `EASO_PLAYNOW.SendPlayNow` sends `play`. | Read |
| Search / profile | `gsea`, `gpro` with `PERS`. | Read |
| Challenge | `chal` with `PERS` and `HOST` (`0x4daf28`). The reply `MODE` is `chal` or `play`. Private `mesg` frames use `TYPE`, `NAME`, `PARM`, `ATTR`, `PRIV`, `TEXT`. The response tokens are `[CHAL]`, `[ACPT]`, `[DECL]`, `[BLCK]`, `[BUSY]`, `[CNCL]`. The menus use games instead, and `chal` has not been seen. | Read |
| Created courts and teams | `ccrt` (`CLOCK`, `COST`, `COURT`, `CVER`), `ctms` (`TEAMS`), `ctbk`, `cbal`, `gbal`, `gcrt`. Uploads for user-created ballers, courts and teams, and the trick book sent after a match. | Read |

### `+ses`

LobbyApi decodes `+ses` at `0x4da0a0`. It reads `IDENT`, `NAME`, `SELF`, `HOST`,
`PARAMS`, `ROOM`, `CUSTFLAGS`, `SYSFLAGS`, `COUNT`, `MINSIZE`, `MAXSIZE`,
`NUMPART`, `SEED`, `WHEN`, `AUTH`, `SESS`. For each player *n* it reads
`OPIDn`, `OPPOn`, `ADDRn`, `LADDRn`, `MADDRn`, `OPPARTn`, `OPPARAMn`, `OPFLAGn`,
and for each partition `PARTSIZEn`, `PARTPARAMSn`. The game layer at `0x2dc1a0`
then uses `WHEN`, `SEED`, `OPPOn`, `OPPARAMn`, `ADDRn`, `MADDRn`, `LADDRn`,
`NUMPART` and `PARTPARAMS0`.

NASCAR's `+ses` sends one `ADDR` and one `OPPO`. This title needs the indexed form.

### Crash or freeze at match start

The client has a race in its EE-to-IOP network call queue. The main thread (every
frame, `0x4d39c4`) and a helper thread (`0x4d2750`) both run the pump at `0x4d2cd0`.
It checks for a finished call, then takes the lock, and does not check again. If the
other thread finished that call in between, the pump replays all 16 old entries in the
ring. Each old blocking call wakes the main thread once more than it slept.

From then on, blocking calls return before their result arrives. The lobby still
works. At `+ses` the game reads the ProtoMangle handle too early and passes a stack
address (`0x01ffebd0`) instead. That causes a DNS query for `X`, then a crash when the
late result overwrites a return address, or a freeze when the IOP stops answering.
Savestates of one crash and one freeze both show that handle and four extra wake-ups.
It can hit either player at any time online, so the server cannot prevent it.

[`SLUS-21126_E31858FD.pnach`](../../../configs/pcsx2/SLUS-21126_E31858FD.pnach) adds
the missing check. Copy it to the `patches` folder of each PCSX2 copy, keep **Enable
Patches** on, and restart the game. A simulation of the pump with savestate memory
replays 16 entries without the patch and none with it. In PCSX2, the first four match
starts with the patch had no crash, freeze or `X` lookup, and a match loaded on both
clients. All four starts before it lost one client.

### Boot from room

The player menu (`useraction.const`) has a "BOOT FROM ROOM" row and the code behind it, but
`show()` only ever hides the row and uses `userIsRoomCreator()` only in a debug trace. No
server reply can bring it back, so a real PS2 or an unpatched PCSX2 never shows it. Being
removed needs no patch.

The same pnach file makes two changes:

- `getAmIRoomCreator` (`0x27c1f8`) reads a flag that the disc sets only when you reopen your
  court from the map, not when you create it. It now compares the ID of your court (`0x2df900`)
  with the ID of the current one (`+0x10bc`).
- The traces in `show()` (script offset `0x111f4`) become: if I made this court, and the row
  is for another player in the court's list, add "BOOT FROM ROOM".

The script was at `0x1dbc8b4` in all four savestates that had it loaded. The patch checks the bytes
around it and changes nothing if they are somewhere else, in which case the row stays hidden.

## Peer traffic

| Piece | Client behavior | Status |
| --- | --- | --- |
| Transport | NetGameUtil on the IOP. The EE builds `"<addr>:<port>:<port>"` and calls `('gmut','conn')` with mode `0x101` or `0x102` (`0x2d1958`, `0x2d1a00`). The choice depends on a host flag at peer `+0x40` (`0x3519b0`). The IOP default is `TCP:~1:1024\tUDP:~1:1024`. | Read |
| Ports | The match uses 3658 at both ends (`0x2d66f0`) and voice uses 6000 (`0x2d40b4`). ProtoMangle replaces the remote port (`0x2ec7f0`). | Read |
| Route | The client skips ProtoMangle when either player's `ADDR` equals their `LADDR` (`0x2d408c`), and connects straight to `ADDR`. It gives up after 10 seconds (`kConnectingTimeoutPeriod`). | Read |
| NAT | ProtoMangle over HTTP on `MANG:MANGP`. The IOP sends `/getPeerAddress?myIP=..&myPort=..&version=1.0` and `/connectionStatus` with `gameFeatureID`. The `sessionID` cookie is `#first&second` for the match and `%first&second` for voice, in game order (`0x2ec320`). | Read |
| Voice | `voipF.irx` is present, and `EASO_VOIP` has methods. Its packets take the relay like the match. No headset was tested. | Read |

### Relay assessment

The client makes one attempt per match and has no second route when it fails, so the
server chooses the route before `+ses`. A client connects straight to `ADDR` only when
a player's `ADDR` equals their own `LADDR`, as for a console on the server's LAN.
Everyone else asks ProtoMangle on TCP 21002, where the adapter answers:

| `REI_NATION_RELAY` | ProtoMangle answer |
| --- | --- |
| `auto`, `always` | The server's own address and UDP 21002. The adapter forwards match and voice packets between the two players. |
| `off` | The other player's probed endpoint, for direct play. |

`auto` relays every match that reaches ProtoMangle, because two PCSX2 copies in Sockets
mode share one address and both report `192.0.2.100`, and because a failed direct attempt
ends the match. The adapter answers `gsta` with `gstafull` and the game stays in the lobby when
no links are free, when a running match has the same `sessionID` (names from other titles can
contain `&`), or when the game has more than two players, because each console sends to every
partner from one port. The disc sets `MINSIZE` and `MAXSIZE` to 2 (`0x2e1d3c`, `0x2e3ddc`, `0x2e3ea0`),
and every game requested in PCSX2 had both. What it shows for `gstafull` is not known. A link belongs to the two addresses signed in at `gsta` and to a random probe
tag, and ends after 5 minutes without packets. Another endpoint at the same address can take
a player's place only after 30 seconds without packets from that player. When a player starts
another match from the same endpoint, the newer match takes it and late probes of the older one are
ignored.

Relayed play between two PCSX2 copies on one PC is verified. Direct play, two separate
networks and physical consoles are not. A console with a public address of its own takes the
direct route, which is also untested.

## Messenger

The menu script reads `BUDDY_SERVER`, `BUDDY_PORT` and `CONTEXT` from the config document and
connects without encryption after sign-in. The adapter serves it on TCP 21003. The commands
are the library that GoldenEye: Rogue Agent also uses, with different roster flags. This section comes from the
disc's code and PCSX2 tests. A player who is not signed in here but is in another title shows as online with that
title's name, through the shared [presence](../../services/presence.md).

`AUTH` (`0x4f1f10`) sends `PROD`, `VERS`, `PRES`, `USER` and the lobby's `LKEY`. The reply's
`TITL` is the game title that the script compares with a friend's to tell a cross-game invite. The server
sends `PING` and the disc returns it, except during a match, when it sends nothing. After the match it goes on
with `EPGT`, `RGET` and `PSET` and does not send `AUTH` again, so the server must keep the socket open. Each request has a fixed `ID` that the reply repeats.

The disc stores `LKEY` only when the player selects a persona (`0x350c40`), not when the lobby
reconnects after a match. The key is therefore the same at every sign-in until the account's
password changes. It is an HMAC of the persona ID with the stored password hash, and works only
while the persona is in the lobby. In PCSX2, after a server restart during a match, both discs first
reopened the Messenger socket without `AUTH`, which the server closed after 30 seconds. About 76
seconds after the lobby sign-in both sent `AUTH` with their old key and Messenger worked again.

| Command | Use |
| --- | --- |
| `PSET` | Own presence: `SHOW` (`DISC`, `CHAT`, `AWAY`, `XA`, `DND`, `PASS`), `PROD`, `STAT`, `EXTR`, `EX`, `ATTR`, `P`. Friends get it as `PGET` with `USER` and `TITL`. |
| `RGET` | `ID=1 LIST=B` for friends, then `ID=2 LIST=I` for blocked players. The reply has `SIZE`, then one `ROST` each with the same `ID`. |
| `USCH` | Player search. The reply has `SIZE`, then one `USER` per match with `ID=3`. |
| `RADM`, `RRSP`, `RDEM`, `RDEL` | Ask, answer (`ANSW` is `Y`, `N` or `B` for block), take back and remove. The other player gets `RNOT`. |
| `RADD`, `RDEL` with `LIST=I` | Block and unblock. |
| `PADD`, `PDEL` | Watch an opponent who is not a friend. The reply body must be empty (`0x4f3a60`). |
| `SEND`, `BRDC` | Message to one or several players, received as `RECV`. Messages for offline players wait in the database. The disc separates recipients with commas, which TSFP also allows in a name. When all of `USER` names one player, only that player gets the message, even if the sender meant several. |
| `GINV`, `GRSP`, `GRVK` | Invite, answer and take back. The other player gets `GNOT` with `TYPE` `I` or `R` (sender in `HOST`), `A` or `D` (sender in `USER`). |
| `EPGT`, `EPST` | Mail forwarding, which the adapter reports as off and refuses. |

`ATTR` on `ROST` and `RNOT` is `R` for a request received, `S` for a request sent and empty for a friend
(`0x4f02b0`, `0x4f3eb8`). The table at `0x63a558` gives each letter's bit. PCSX2 confirmed `S`. An entry
with `T` showed as a friend. `RNOT CHNG=A` without a flag turns a pending entry into a friend, and
`CHNG=D` deletes it. The player who accepts or blocks a request needs an `RNOT` too, because the disc updates
its own entry (`0x4f3eb8`) but redraws the list only on `RNOT` (`0x4f37a8`).

The disc has two texts for a failed `SEND`: `full` says the recipient's inbox is full, and any
other status says the service may be down (`handleDefaultError` in `eaMssngr.const`, `0x4e54a4`). Neither fits a
block, so the adapter accepts the message, drops it and sends the player a `RECV` from
`EA_ADMIN` with `NOREPLY=1`. That field gives the disc's own "EA Admin" contact, which can't be answered
(`0x4e60a8`, `0x307a68`). The sender's own chat window still lists the undelivered line, because
the disc's script adds it right after sending, without waiting for the reply.

Challenge in the Messenger menu did not use `GINV` in PCSX2. It creates a game with `gcre` and asks the friend
with a private `mesg`, and the friend's acceptance is a `gjoi`.

The disc ignores `GNOT` from a player outside its roster (`0x4f1790`). For such an invite the adapter
first sends a `ROST` without a flag, then the invite a second later. `ADMN`, and the lobby's
`budd` push for tournament opponents (`0x4f73c8`), are not used.

The adapter checks for a block, or an ended friendship, before each presence change, since another
title may have made one. The watcher then sees the player go offline. A block also ends the open `GINV` invites
between the two players, which is covered by automated tests only.

## Match reports and records

After a match each client signs in again on a new socket and sends `rank`, then
`ctbk` with the player's trick book (`TRCKBK`, an `l*` array). The `rank` callback
(`0x33f078`) is empty, but `ctbk` goes through `0x2de4e8`, so with no reply the lobby
shows "A connection error has been detected". Its handler (`0x2e5720`), like the
one for `ctms` (`0x2e6c90`), reads only the reply status.

`rank` is built at `0x2e73a0` and sent at `0x33ed28`. All numbers are decimal.

| Fields | Meaning |
| --- | --- |
| `AUTH`, `WHEN` | From `+ses`. `WHEN` goes back as text (`%d.%d.%d %d:%02d:%02d`). |
| `GAMEMODE` | 0 World Challenge, 1 NBA Challenge, 2 Exhibition, 3 Shoot Around (`0x278b98`). |
| `GAMETYPE` | 0 for 3 on 3, 1 for a dunk contest (`0x278c08`). |
| `VENUE`, `DISC`, `DISC0`, `DISC1`, `DISCTIME`, `DISCUNPLUG`, `DESYNC`, `PADUNPLUG`, `PADUNSTBL` | Court and disconnect flags. `DISC0` or `DISC1` is 1 for a player whose connection was lost and 2 for one who chose Quit in the pause menu. The quitting console tells the other one, so both report 2 (`0x2d6218`, `0x2d5eb0`). `DISCTIME` was 558692 and 561107 after a 9-minute game, so it looks like the match length in ms. |
| `NAMEn`, `ROOMn`, `SCOREn`, `TEAMn` | Per player. |
| `WINSCORE`, `TEAM0SCR`, `TEAM1SCR`, `DUNKn`, `AODUNKSn`, `REBOUNDn`, `STEALSn`, `BLOCKn`, `SHOTSn`, `BASKETn`, `LSHOTSn`, `ALSHOTSn`, `TRICKPTn`, `GAMEBRKn` | 3 on 3 only. |
| `BESTSTCn`, `DUNKn`, `TRICKn`, `FRBALLn`, `PROPn`, `FAILn`, `UNIQn` | Dunk contest only. |
| `SKU`, `REPT` | Product and reporting persona. |

Both clients report the same match. `results.go` keeps the two players of each
started game, saves the first valid report and ignores the second. The report must have that game's
`WHEN`, which it did in all 25 results saved in PCSX2. Both are answered after the save, so the
stats and Customization screens have the new totals. The record is in
memory, so a report that arrives after a server restart is not counted. Each match also has a
random key that is saved with both players' totals. If the save works but its answer is lost, the
second report finds that key and does not count the match again.

The totals go back as `l*` text, comma-separated hex numbers (`0x4e3a58`). Each screen
has its own source. The stats screen reads `gpro`, the user profile reads `STAT` in the
`user` reply (`0x2f2724`), and the court's player card reads `S` in `+usr` (`0x2e16a8`).
`S` has the `STAT` layout in a 0x84-byte buffer. The adapter sends a new `+usr` to the
court when a result is saved.

- `STAT` has 16 slots: 1 games, 2 rep, 3 and 4 World wins and losses, 6 World
  disconnects, 7 forfeits, 8 team, 9 to 11 Exhibition wins, losses and disconnects,
  12 to 14 the same for NBA, and 15 balance.
- `INFO` has 155 slots. The stats screen (`0x279ac8`) shows the best game and the
  total of steals (2, 3), trick points (4, 5), dunks (7, 8), blocks (11, 12),
  gamebreakers (13, 14) and boards (19, 20), and the baller's ten attributes from 135.

The adapter's own choices: a match counts as a win or loss only when a score reaches
`WINSCORE`, or with no disconnect flags when the report has no `WINSCORE`. Any other
match adds one game, and a disconnect for the flagged player.

`STAT` has no dunk contest slots. A contest always counts in the Exhibition record, also when
its `GAMEMODE` is World Challenge, because EA's manual and guide say that contests are "strictly
for fun". The guide adds "no rankings or points".

Quitting is different. The disc warns that it "will result as a loss and may have an effect
on your reputation", so the player who quits gets a loss and a forfeit, and the other a win.
The [PS2 manual](https://archive.org/stream/ps2_NBA_Street_V3_USA/NBA_Street_V3_USA_djvu.txt)
charges "a loss and a disconnect for exiting a ranked game before it is finished". The disc marks
the two apart, with 2 for a quit and 1 for a lost connection, and `STAT` has a slot for each, so
the adapter keeps them apart too.

A lost connection is not a loss. For network problems the disc's own message says that the
results "will be discarded" and that a player "may not be penalized with a Disconnect or a
Forfeit". The cost is that pulling the cable avoids a loss, though it shows as a disconnect.

### Pausing

The Quit row is in the pause menu, and nothing else on the disc makes a console report a quit.
An online pause has two conditions (`0x2eb670`):

- The player has pauses left. The limit is `MAX_PAUSE` in the config document, read at the start
  of each match. Without the key it is 0 and Start only shows "You have no pauses left", so the
  adapter sends 3. What retail sent is unknown.
- The player has the ball. If not, the game shows "You must have the ball to pause".

A pause has no time limit of its own. The pause menu opens on both consoles. In PCSX2 the pauser's
Resume continued at once. When the opponent chose Resume Game, both consoles counted down 30
seconds first (`0x2eb8f8`, `0x2eb548`).

### Rep and Street Points

The disc only stores and shows these online, and the server adds them up. Its loading tips
describe retail's rules: "World Challenge games affect your Reputation", "In World Challenge you
earn Reputation to increase your standings on the Leaderboards" and "World Challenge games earn
you Points whether you win or lose, but wins are worth more". The manual says to "build a rep,
and earn street points in World Challenge Mode playing 3-on-3", and the
[official guide](https://archive.org/stream/nba-street-v-3-guide/NBA_Street_V3_Guide_djvu.txt)
agrees. So only a 3 on 3 World Challenge counts, and a loss pays less than a win. The quotes from
both come from scanned text. No source gives retail's online amounts, so the ones below are ours.

| Rule | Our amount | Based on |
| --- | --- | --- |
| Rep of a new baller | 100 | The formula below divides one player's Rep by the other's. From 0, a win against another new baller gains nothing. From 1, a player with 50 Rep who loses to a new baller falls back to 1. From 100, that costs 2. The manual says that an offline baller starts with "next to none", but the online value is a server setting. |
| Rep for a win | 8 × opponent's Rep ÷ own Rep | The disc's offline rule (`0x2be3e0`), rounded up, at most 100. Two equal players: +8. |
| Rep for a loss or forfeit | −4 × own Rep ÷ opponent's Rep | The same rule. Two equal players: −4. Rep stays between 1 and 9999. |
| Street Points for a win | 500 | The disc's offline event table (`XDBEVENT.ADF`), where column 60 looks like the prize: 250 is the most common, then 500. The guide's event list has prizes in the same range. A pair of shoes costs 750. |
| Street Points for a loss | 100 | The smallest amount in that column. A forfeit pays nothing. |
| Lost connection | No change | The disc's "will be discarded" message above. |

Rep is `STAT` slot 2, and the client sends the host's back as `OPPARAM0`, which picks the
computer teammates and difficulty. Street Points are slot 15 (`0x209248`), spent in
Customization. `cbal` and `ccrt` send `COST`, what was spent since the last upload, and the
adapter subtracts it. `cbal` with `BNEW=1` is a new baller. It resets Rep to 100 and Street
Points to 0, because the disc warns "You will lose all Reputation, Points and Clothing".

`EASO_LOBBY.SendScoreReport` is a second report builder with `REPT`, `SCORE0`,
`SCORE1`, `VERS`, `SLUS`, `FROM`, `DISC`. The disc also has builders for `chal`, `quik`,
`sviw` and `sdta`, which have not been seen from the menus, and sends `line` with
`/QUIT NOW` without waiting for a reply. `EASO_CAREER` reads trophies, medals and the last ten games.

## Stats

What the public [stats document](../../services/stats.md) reports:

| Field | Value |
| --- | --- |
| `players_online` | Personas with a lobby socket, plus both players of each match in progress, who close their lobby sockets when it starts |
| `players_in_lobbies` | Of those, players in an open game or a match |
| Courts | Not listed, because they are chat rooms |
| Games | `game-<n>`, `waiting` from `gcre` and `playing` from `+ses`, with the mode as `game_type` |
| `attributes` | `dunk_contest` |

A match ends in the document when either player signs in again, or after 2 hours.
`map` is `null`, because the court numbers have not been matched to names.

## Player Feedback

`rept` (`0x32bdac`) sends `PERS`, `TYPE`, `TEXT`, `LANG` and `PROD`, and the menu waits for the
reply without a timeout. `TYPE` is `honest` or `goodsession` for praise, and `badname`,
`cheating`, `screaming`, `harassment`, `language`, `racist` or `disruptive` for a complaint
(`rptuser.const`). The reply handler (`0x32bf00`) shows success on an empty status. The adapter
saves one complaint per account and target in `player_reports`, as NASCAR does. It logs praise
and never logs or saves `TEXT`.

## Rankings

`EASO_LEADERBOARD` draws whatever the server lists. The online main menu opens it on
World Challenge, with the player's own row in blue below the list.

`cate` sends `VIEW`, which was `PS2.en`. The reply (`0x4defc8`) has the totals
`CC` (categories), `IC` (indexes) and `VC` (variations), and one comma list `R`: a category name and its
number of indexes, for each index a name and its number of variations, and for each variation a
name, a number, a parameter count and that many numbers. Names hold 31 characters.

`snap` (`0x4e0190`) sends `CHAN` (6 to 9), the positions `CI`, `II` and `VI`, `SEQN` and one of these:

| Fields | Request |
| --- | --- |
| `START=0`, no `RANGE` | The full list. |
| `BUDDIES=a,b` | These players only. `$` stands for an empty name. |
| `FIND=a`, `RANGE=1` | One player's place. The disc sends it for the player after each list, and for a single friend. |

The reply (`0x4df3e8`) must repeat `CHAN` and `SEQN`. `RANGE` is the number of rows
that follow, `CC` the number of columns, `FC` the fixed ones, and `COLNAMEn`, `COLDESCn`,
`COLPARAMn` (`l`, `c` or `r`) and `COLWIDTHn` describe each column. Each row is a `+snp`
(`0x4d96ac`) with `R` rank, `P` points, `O` online, `N` name and `S`, the text of every
column. Rank and name are shown only when `S` includes them.

The menu only ever asked for category 0 and has no control for another one. Its script has toggles for
indexes (L1/R1) and variations (L2/R2), so the adapter puts every list in one category. In PCSX2 all
seven lists open and both toggles work. `RNK` above the list is `RANK` from the `user` reply (`0x4e46d0`).

Rows appear in the order the server sends them. The disc sorts only when the player presses Square
(`0x3124d8`), by value if every cell in the column is a number.

The lists are the adapter's own choice, because retail's are unknown: World Challenge by
Rep and by wins, and trick points, dunks, blocks, steals, rebounds and gamebreakers by total
and by best game. Rep comes first because the disc says that it raises a player's standing.
A player appears after one saved match.

## Unused online code

The disc has online code for three features that players can't reach from the retail menus,
so the server isn't expected to support them.

- **Tournaments.** The menu script names `easn/tourney` screens that are not on the disc.
  What is left is `EASO_TOURNEY`, a client on its own Aries connection (`0x4eb5c0`, product
  `EASOTourney 2.0`). It authenticates with `USER` and `AUTH` and sends `#cre`, `#new`,
  `#joi`, `#lea`, `#sea`, `#mem`, `#get`, `#del` and `#qwk`, with fields such as `TID`,
  `FORMAT`, `ROUNDLEN`, `ROUND`, `TEAM` and `SEED`. The script passes in the server address.
- **Roster updates.** Only generic menus that the game never opens ask for a new roster. The
  last step is a stub that prints "Stubbed rosterDownloadComplete called".
- **Online trophies and awards.** The stat book screens (`easn/statBook`) are on the disc,
  but only the same unopened menus lead to them, and their medal and trophy icons are missing.
  The trophies in the offline game are separate.

EA's website did list [weekly event nights](https://web.archive.org/web/20070109234444/http://www.easportsbig.com/games/nbastreetv3/onlineplay/home/onlineevents.jsp?ncc=1)
for the game. They were played as normal online games. No page for a tournament with brackets or
sign-ups was found in the archive, which has gaps.

Why this code is there is an inference: it looks left over from online menus that EA shared
between games. The default news address, for example, is a FIFA 05 page.

## Other hosts

`demangler.ea.com` and `easo.ea.com` are the client's defaults for ProtoMangle and
its web pages. The config document replaces both.
`plum.pogocorp.com` and `peach.pogocorp.com` appear in an `AUTOLOGINTEST` path
and look like leftover development hosts.

## Comparison with NASCAR 04

| Area | Reuse | Difference |
| --- | --- | --- |
| Aries framing, `@tic`, `@dir`, `addr`, `skey`, `~png` | Same handlers | Port 21000 instead of 10600. |
| Config bootstrap | Same `news` handler | Document `7` with subtag `new7`, not document 0. Keys are `BUDDY_SERVER`/`BUDDY_PORT`, not `BUDDY_URL`. |
| Accounts and personas | Same commands and fields | The terms page must load before `acct` is sent. |
| Rooms | `room`, `move`, `+rom`, `+usr`, `+who` | `sele` asks for `GAMES` and `MYGAME`, and rooms are `City.Court`. |
| Matchmaking | None | `gcre`/`gjoi`/`gsta`/`gqwk` with `+gam`/`+mgm`/`+agm` and indexed `+ses`. |
| Peer setup | ProtoMangle format | NetGameUtil, not CommSRP. `peer.go` relays on port 21002, which `MANGP` announces, so it does not share UDP 3658 with NASCAR. |
| Messenger | Same socket protocol | Friends are asked first, search returns `USER` instead of `ROST`, and there are game invites. |
| Stats | `rank`, `snap` shape | The report fields are title-specific. `snap` names its list by `CI`, `II` and `VI`, not `INDEX`. |
