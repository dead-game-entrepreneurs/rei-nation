# Battlefield 2142 on PC: FESL

The `bf2142` title is Battlefield 2142's EA sign-in (FESL): EA accounts,
soldiers (personas), entitlements and the GameSpy pre-auth ticket. Everything
else the game does online is GameSpy (GP, server lists, peerchat, stats) and
runs on [renwspy](https://github.com/dead-game-entrepreneurs/renwspy).

The handlers are a port of renwspy's FESL service, itself a port of OpenSpy's
`code/FESL` and its web backend. OpenSpy kept EA accounts as GameSpy users;
here they are Rei Nation accounts and personas, and renwspy only gives each a
GameSpy profile ([links](#gamespy-links)).

## Status

| Feature | Status |
| --- | --- |
| SSL 3.0, login, soldiers, entitlements, pre-auth ticket | 🧪 covered by automated tests |
| A retail client signing in | ❓ untested ([retail tests](#retail-tests)) |

`bf2142` is opt-in: it needs a certificate and renwspy's link token, so an
unset `REI_NATION_GAMES` leaves it out (`app.OptInGames`).

## Startup

1. Run `make bf2142-certs LINK_TOKEN=<renwspy's secrets/ea_link_token>`
   beside `compose.yaml`. It writes `bf2142-certs/` (`BF2142_DIR=` names
   another directory; `REI_NATION_BF2142_CERT_DIR` must match): a FESL
   certificate shaped like OpenSpy's sample ([certificate](#certificate-and-key))
   and its key, a saved-login key ([saved logins](#saved-logins-encryptedinfo))
   and the link token. openssl runs in the pinned golang image, so the host
   needs only Docker, and no file that exists is overwritten. Without
   `LINK_TOKEN` it makes a new token, which renwspy then needs in
   `RENWSPY_EA_LINK_TOKEN_FILE` (renwspy `docs/services/ealink.md`).
2. Give the files to UID 65534 (the container user), as the target prints,
   and set `REI_NATION_BF2142_STRCRYPT_KEY=/bf2142-certs/strcrypt-key.pem` to
   accept saved logins.
3. Run renwspy on the same host: Rei Nation calls its health listener,
   `http://127.0.0.1:18120` by default (`REI_NATION_BF2142_RENWSPY_URL`).
4. Add `bf2142` to `REI_NATION_GAMES`, redirect `bf2142-pc.fesl.ea.com` to
   `REI_NATION_PUBLIC_IP`, and allow TCP 18300.

## Settings

| Setting | Default | Meaning |
| --- | --- | --- |
| `REI_NATION_BF2142_CERT`, `REI_NATION_BF2142_KEY` | `/bf2142-certs/fesl-cert.pem`, `fesl-key.pem` | FESL certificate chain (leaf first) and RSA key, PEM |
| `REI_NATION_BF2142_LINK_TOKEN_FILE` | `/bf2142-certs/link-token` | Bearer token for renwspy's link endpoint |
| `REI_NATION_BF2142_RENWSPY_URL` | `http://127.0.0.1:18120` | renwspy's health listener |
| `REI_NATION_BF2142_TLS` | `false` | Also serve clients that offer TLS 1.0 or later ([SSL 3.0](#ssl-30)) |
| `REI_NATION_BF2142_STRCRYPT_KEY` | unset | RSA key (PEM) for saved logins; unset refuses them ([saved logins](#saved-logins-encryptedinfo)) |
| `REI_NATION_BF2142_TOS` | unset | File whose text GetTos returns as is |
| `REI_NATION_BF2142_MESSAGING_HOST`, `_PORT`, `REI_NATION_BF2142_THEATER_HOST`, `_PORT` | empty, 0 | Hello's `messengerIp`, `messengerPort`, `theaterIp`, `theaterPort`; OpenSpy's compose file set none |

| Constant | Value | Source |
| --- | --- | --- |
| Port | TCP 18300 | OpenSpy compose service `FESL-bf2142` (`18300:30837`) |
| Domain partition, subdomain | `eagames`, `bf2142` | the `domainId` and `subdomainId` BF2142 sends in GetObjectInventory, as OpenSpy's backend matched them |

## Accounts and soldiers

A FESL account is a Rei Nation account: the name and password that sign in to
every other title sign in here, and soldiers are its personas, so a name taken
in any title is taken here. Passwords are checked like the other titles'
(bcrypt, or a migrated TSFP hash; `internal/service/password`).

| Transaction | Storage |
| --- | --- |
| Login | `Account(name)`; NuLogin: `AccountByMail(nuid)` |
| AddAccount | `CreateAccountWithProfile`: the account (name, bcrypt hash, e-mail, `countryCode` as the location) and its profile's `DOBDay`, `DOBMonth`, `DOBYear`, `zipCode` (the keys GoldenEye's account screens use) in one transaction, committed only once renwspy has linked the account; a refused or failed link keeps nothing, so the name stays free |
| GetAccount | the account and that profile; `gender` is always `M`, as OpenSpy's default |
| UpdateAccount | the e-mail, when sent and different; the country is not changed |
| GetSubAccounts, NuGetPersonas | `Personas`, by persona ID |
| AddSubAccount, NuAddPersona | `CreatePersona` |
| DisableSubAccount | `DeletePersona`, which deletes the persona in every title, with its friends, blocks and mail |

Account and soldier names must also be valid GameSpy unique nicks, since
renwspy gives each a profile with that nick: at most 20 bytes, characters
`#` to `}` except `\`, `,`, `/` and `@`, not starting with `@`, `+`, `#` or
`:`. Other names get error 21 (`Account.ScreenName`).

## GameSpy links

renwspy keeps a GameSpy user per account and a GameSpy profile per soldier
(renwspy `docs/services/ealink.md`). Rei Nation asks for them with
`POST /api/ea/v1/link` on renwspy's loopback health listener, a Bearer token,
and a 3 s timeout (`link.go`):

| When | Request | Used |
| --- | --- | --- |
| Login, NuLogin, AddAccount | `account_id`, `account` | `userId` and `profileId` (the account's hidden profile) |
| LoginSubAccount, NuLoginPersona | plus `persona_id`, `persona` | `profileId` (the soldier's profile) |
| GameSpyPreAuth | the selected soldier, else the account, with `ticket: true` | `ticket`, `challenge` |

renwspy answers 409 or 422 when it refuses a name (a GameSpy nick held by someone
else); the client then gets 122. Any other failure, renwspy down included,
gets 99, or 122 for GameSpyPreAuth, which has no other error.

## SSL 3.0

BF2142-era clients use EA's ProtoSSL, which speaks SSL 3.0 (OpenSpy
`core/SSL/OpenSSL/SSL/SSLTCPDriver.cpp`: "MOHPA uses SSL2, BF2142 uses SSL3").
Go's `crypto/tls` has no SSL 3.0, so `internal/protocol/ssl3` implements the
server side of RFC 6101 with only what these clients need. It is a copy of
renwspy's `pkg/protocol/sslv3`, which also serves Nintendo DS sign-in.

- Record layer (types 20 to 23, version 3.0, 16 KiB fragments).
- Full handshake with RSA key exchange: ClientHello (SSL 3.0 form, or the
  SSL 2.0-compatible form of RFC 6101 appendix E), ServerHello with a random
  32-byte session ID, Certificate (the configured chain as given),
  ServerHelloDone; ClientKeyExchange (bare RSA block; a TLS-style 2-byte
  length prefix is tolerated), ChangeCipherSpec, Finished; then the server's
  ChangeCipherSpec and Finished.
- SSL 3.0 key derivation, record MAC (pad_1/pad_2) and Finished hash.
- `SSL_RSA_WITH_RC4_128_MD5` (0x0004) and `SSL_RSA_WITH_RC4_128_SHA`
  (0x0005); the first one in the client's list wins.
- The pre-master secret is decrypted with `rsa.DecryptPKCS1v15SessionKey`; a
  bad block continues with a random secret, so the client's Finished fails.
- Fatal alerts on errors, close_notify on Close; no resumption,
  renegotiation or compression.
- The handshake must finish within 20 seconds, or the connection closes and
  frees its slot.

With `REI_NATION_BF2142_TLS=true`, a client whose ClientHello offers TLS 1.0
or later, even one split across up to 8 records, is handed to `crypto/tls` (OpenSpy
later served TLS only, for a patched client); SSL 3.0 clients on the same
port still get SSL 3.0.

### Certificate and key

OpenSpy's sample files (`docker-support/x509.pem`, `rsa_priv.pem`) were a
self-signed 1024-bit RSA certificate signed with sha1WithRSAEncryption, CA
flag set, C=US and every other name field empty, long expired, with a PKCS #1
key. `ssl3.LoadConfig` reads PEM chains and PKCS #1 or PKCS #8 keys; the key
must match a leaf Go can parse. Use 1024 bits: ProtoSSL's limits on larger
keys are unverified.

That an expired, empty-name certificate was used at all suggests the client
does not verify certificates as TLS clients do. Revival projects rely on a
widely described ProtoSSL flaw: the client checks the issuer name against its
built-in EA authorities but not the signature or dates. This is a candidate,
not read from client code. No key material is committed; tests generate keys.

`make bf2142-certs` makes the sample's shape, valid for 20 years. Its subject,
and so its issuer, is `BF2142_CERT_SUBJ` (default `/C=US`): if a retail client
refuses it, naming one of EA's authorities there is the candidate fix.

## Wire format

Frames are Aries frames (`internal/protocol/aries`): type (`fsys`, `acct`,
`subs`, `dobj`), id, total length, then `key=value` lines ending in one NUL.
The title keeps its own body helpers (`wire.go`) rather than
`internal/protocol/fesl`, which follows GoldenEye: OpenSpy's dialect numbers
the server's packets instead of echoing the client's code word, reads values
raw and URL-encodes with curl's character set.

- Server ids: a per-connection counter from 1, except the MemCheck after
  Hello (id 0) and Ping (id 1), all with the `0x80000000` bit. The client's id
  is never echoed.
- The first occurrence of a key wins; a line without `=` is a key with an
  empty value; numbers are read like C `atoi`.
- Replies carry the request's `TID`. Replies OpenSpy built through a callback
  omit a `TID` of -1; the others (Hello, GetAccount, GetTos, GetCountryList,
  GetTelemetryToken, RegisterGame, GetEntitlementByBundle) copy it as given.
- URL encoding is curl's (everything except `A-Za-z0-9-._~` as `%XX`).
- Dates use strftime `%h-%e-%g %T %Z`, for example `May- 1-08 08:30:52 UTC`,
  then URL encoding: Hello's in `GMT`, inventory dates in `UTC`.

### Errors

`TXN=<txn>`, optional `TID`, `errorContainer=[]`, `errorCode=<n>`. Code 21
adds `errorContainer.0.fieldName` and `errorContainer.0.fieldError`.

| Code | Meaning (OpenSpy `FESLPeer.h`) | Sent for |
| --- | --- | --- |
| 21 | custom field error | `Account.EmailAddress` (an invalid e-mail; in UpdateAccount, one in use), `Account.ScreenName` (invalid name) |
| 99 | system error | storage or renwspy failures (not a refusal) |
| 101 | no such account | unknown name, a soldier not on the account, a saved login that does not decrypt, soldier commands before a login |
| 122 | password does not match | wrong password; renwspy refused the link |
| 160 | account exists | AddAccount with a name or e-mail in use; a soldier name in use |
| 182 | no error | the success reply of AddSubAccount and NuAddPersona |

## Messages

| Type, TXN | Request fields | Reply |
| --- | --- | --- |
| fsys Hello | (any) | fsys Hello: `domainPartition.domain`, `messengerIp`, `messengerPort`, `domationPartition.subDomain` (sic), `activityTimeoutSecs=240`, `curTime="<date GMT>"`, `theaterIp`, `theaterPort`; then fsys MemCheck id 0: `memcheck.[]=0`, `type=0`, `salt=<unix time>` |
| fsys MemCheck, Ping | | none |
| fsys Goodbye | | none; the server closes the connection |
| server: fsys Ping | | id 1 every 120 s: `TXN=Ping`, `TID=<seconds since start>` |
| acct Login | `name`, `password`, `returnEncryptedInfo`; or `encryptedInfo` | `lkey` (24 hex digits; OpenSpy: at most 26 for BF2142), `displayName`, `userId`, `profileId` (the account's GameSpy profile), `encryptedLoginInfo` (when set), `entitledGameFeatureWrappers.[]` and per feature `.gameFeatureId`, `.status`, `.entitlementExpirationDays=-1`, `.entitlementExpirationDate=`, `.message=` |
| acct NuLogin | `nuid` (e-mail), `password`, `returnEncryptedInfo`; or `encryptedInfo` | as Login, without the features |
| acct GetSubAccounts, NuGetPersonas | | `subAccounts.[]` (`personas.[]`), `.<i>="<name>"`; held until a login on the connection |
| acct LoginSubAccount, NuLoginPersona | `name` | `lkey`, `profileId` (the soldier's GameSpy profile), `userId` |
| acct AddSubAccount, NuAddPersona | `name` | error 182 on success |
| acct DisableSubAccount | `name` | `TXN` and `TID` |
| acct AddAccount | `name`, `password`, `email`, `countryCode`, `zipCode`, `DOBDay`, `DOBMonth`, `DOBYear` | `userId`, `profileId` |
| acct GetAccount | | `parentalEmail` (OpenSpy's fixed EA address), `countryCode`, `countryDesc`, `thirdPartyMailFlag=0`, `dobDay`, `dobMonth`, `dobYear`, `name`, `email`, `profileID`, `userId`, `zipCode`, `gender=M`, `eaMailFlag=0` |
| acct UpdateAccount | `email` | `TXN`, `TID` |
| acct GameSpyPreAuth | | `challenge` (when not empty), `ticket`, both URL-encoded |
| acct GetCountryList | | `countryList.<i>.description`, `.ISOCode`: the Americas and Europe except the Caribbean, plus AU NZ PR ZA CN JP HK GU KR PH EG LY IN PK AF MY ID SG TH, by name (OpenSpy `Models/Country.cs`, in `countries.go`) |
| acct GetTos | | **fsys** GetTos: `tos="<text>"` |
| acct GetTelemetryToken | | `telemetryToken="teleToken"`, `enabled=0`, `disabled=1` |
| acct RegisterGame | | `TXN`, `TID` |
| acct SendAccountName, SendPassword | | none |
| subs GetEntitlementByBundle | | subs: `EntitlementByBundle.[]=0` |
| dobj GetObjectInventory | `domainId`, `subdomainId`, `partitionKey`, `objectIds.[]`, `objectIds.<i>` | dobj: `entitlements.[]`, then per item `entitlements.<i>editionNo`, `objectId`, `dateEntitled`, `useCount`, `entitleId` (no dot after the index, as OpenSpy); no reply without `objectIds.[]` |
| anything else | | none (logged) |

### Entitlements

Every account has what OpenSpy's backend hard-coded for BF2142: game feature
2590 (status 0, no expiration; `GameFeatureRepository.cs`), and, when
GetObjectInventory names `eagames`, `bf2142`, `online_content` and
`bf2142_bp1` (the Northern Strike booster pack), two items with entitle IDs
114793868 and 245445381, entitled 2008-05-01 08:30:52 UTC
(`ObjectInventoryRepository.cs`). Nothing is stored per account.

### Saved logins (encryptedInfo)

OpenSpy `StringCrypter`: when a login asks `returnEncryptedInfo=1`, the
server seals `\name\<n>\password\<p>` (NuLogin: `\nuid\...`) with RSA PKCS #1
v1.5, base64-encodes it, and returns it URL-encoded as `encryptedLoginInfo`.
The client sends it back as `encryptedInfo`; the server decrypts it and reads
the name, password and `returnEncryptedInfo`. A sealed string that does not
decrypt, or a server without a key, gets 101. Names or passwords holding a
backslash are not sealed.

## State, stats and logs

Per connection: the sequence counter, the account and its GameSpy IDs, the
session key, the selected soldier, the soldier list, held persona-list
requests and the sealed login. A connection silent for 240 s is closed.

[Stats](../../services/stats.md) count each connection signed in to an
account; games are GameSpy's, so the title reports no lobbies.

Info lines: `fesl login accepted` (account ID, name, GameSpy user and profile
IDs), `fesl login rejected` (name or account ID, reason), `fesl login not
linked`, `fesl persona selected`, `fesl persona created`, `fesl persona
refused`, `fesl persona deleted`, `fesl account created`, `fesl account
refused`, `fesl preauth ticket issued`, `fesl preauth refused`, `fesl user
left`, `fesl unknown command`; each transaction is a debug `fesl request`. E-mail
addresses, passwords, session keys, sealed logins and tickets are never
logged.

## Differences from renwspy's port

- Accounts and soldiers are Rei Nation's, not GameSpy users with partner code
  20; renwspy only links them to GameSpy profiles. No BF2142 accounts existed
  on the public renwspy server when FESL moved.
- Passwords are bcrypt (OpenSpy also accepted the stored password's MD5).
- No per-IP login rate limit (renwspy answered 121); no Rei Nation title has
  one.
- Entitlements are only the built-in ones; renwspy also read per-account rows
  that were never written.
- Before a login, the soldier commands (LoginSubAccount, NuLoginPersona,
  AddSubAccount, NuAddPersona, DisableSubAccount) answer 101 and
  GameSpyPreAuth 122; OpenSpy acted on user 0, which its backend refused.
  GetSubAccounts and NuGetPersonas wait for the login and answer with their
  own TIDs; UpdateAccount answers success without changing anything, and
  GetAccount answers with empty account fields.
- Soldier lists are read from storage for each list and selection, so a
  soldier deleted on another connection or in another title is gone.
- UpdateAccount keeps the country.

## Retail tests

Not yet verified against a real game:

- BF2142's ProtoSSL negotiates SSL 3.0 with RC4 (which suite it prefers) and
  sends an SSL 3.0 ClientHello.
- Which certificates BF2142 accepts (the issuer-name weakness; RSA key sizes
  above 1024 bits); whether patched clients offering TLS work.
- The Hello values BF2142 needs for messaging and theater.
- That BF2142 accepts the inventory keys without the dot and GetTos as an
  `fsys` packet.
- Whether GP accepts the ticket for the soldier's profile and the game then
  shows the soldier in server browsing and stats.
- Whether BF2142 limits soldiers to four (OpenSpy's error 163 is never sent).
- Whether clients echo the server Ping.
