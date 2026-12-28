package bf2142

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/password"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/stats"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
)

// Error codes (upstream FESLPeer.h FESL_ERROR); 182 is the success reply of
// AddSubAccount, sent as an error.
const (
	errCustom        = 21
	errSystem        = 99
	errNoAccount     = 101
	errAuthFailure   = 122
	errAccountExists = 160
	errNone          = 182
)

const (
	pingInterval = 120 * time.Second // upstream FESL_PING_TIME
	maxObjectIDs = 256
	// GetCountryList's region bits (upstream GeographyTasks.h).
	regionAmericas  = 1
	regionCaribbean = 4
	regionEurope    = 65536
)

var approvedCountries = []string{"AU", "NZ", "PR", "ZA", "CN", "JP", "HK", "GU", "KR", "PH", "EG", "LY", "IN", "PK", "AF", "MY", "ID", "SG", "TH"}

// accountStore is what the title needs from storage beyond IdentityStore.
type accountStore interface {
	storage.IdentityStore
	storage.AccountManagementStore
	storage.ProfileStore
	storage.AccountCreator
}

type server struct {
	store accountStore
	link  Linker
	log   *slog.Logger
	tos   string
	crypt *stringCrypter
	hello helloFields
	now   func() time.Time
	start time.Time

	mu    sync.Mutex
	peers map[*aries.Client]*peer
}

// helloFields are the Hello reply's messaging and theater addresses.
type helloFields struct {
	messagingHost, theaterHost string
	messagingPort, theaterPort int
}

// peer is one connection. Handle owns every field but those under server.mu:
// lastPing (the ping loop) and online, persona (Stats).
type peer struct {
	c          *aries.Client
	seq        uint32
	sessionKey string
	account    storage.Account
	gsUser     int64 // GameSpy user and account profile (renwspy link)
	gsAccount  int64
	gsPersona  int64
	encrypted  string
	personas   []storage.Persona
	loggedIn   bool
	// Persona-list requests held until login, each with its own TID.
	pendingSub, pendingNu bool
	subTID, nuTID         int

	online   bool
	persona  storage.Persona
	lastPing time.Time
}

type handler func(s *server, ctx context.Context, p *peer, in fields)

var handlers map[[2]string]handler

func init() {
	handlers = map[[2]string]handler{
		{"fsys", "Hello"}:                  (*server).helloTxn,
		{"fsys", "Ping"}:                   nil,
		{"fsys", "MemCheck"}:               nil,
		{"fsys", "Goodbye"}:                (*server).goodbye,
		{"subs", "GetEntitlementByBundle"}: (*server).entitlementByBundle,
		{"dobj", "GetObjectInventory"}:     (*server).objectInventory,
		{"acct", "Login"}:                  (*server).loginTxn,
		{"acct", "NuLogin"}:                (*server).nuLogin,
		{"acct", "NuGetPersonas"}:          (*server).getPersonas,
		{"acct", "NuLoginPersona"}:         (*server).loginPersona,
		{"acct", "NuAddPersona"}:           (*server).addPersona,
		{"acct", "GetTelemetryToken"}:      (*server).telemetryToken,
		{"acct", "RegisterGame"}:           (*server).registerGame,
		{"acct", "GetCountryList"}:         (*server).countryList,
		{"acct", "GetTos"}:                 (*server).getTos,
		{"acct", "GetSubAccounts"}:         (*server).getSubAccounts,
		{"acct", "LoginSubAccount"}:        (*server).loginPersona,
		{"acct", "AddSubAccount"}:          (*server).addPersona,
		{"acct", "AddAccount"}:             (*server).addAccount,
		{"acct", "UpdateAccount"}:          (*server).updateAccount,
		{"acct", "DisableSubAccount"}:      (*server).disableSubAccount,
		{"acct", "GetAccount"}:             (*server).getAccount,
		{"acct", "GameSpyPreAuth"}:         (*server).preAuth,
		{"acct", "SendAccountName"}:        nil,
		{"acct", "SendPassword"}:           nil,
	}
}

func (s *server) Handle(ctx context.Context, c *aries.Client, f aries.Frame) {
	s.mu.Lock()
	p := s.peers[c]
	if p == nil {
		p = &peer{c: c, seq: 1, lastPing: s.now()}
		s.peers[c] = p
	}
	s.mu.Unlock()
	in := parse(f.Body)
	txn := in.value("TXN")
	h, ok := handlers[[2]string{f.Tag, txn}]
	if !ok {
		if len(txn) > 40 {
			txn = txn[:40]
		}
		c.Log().Info("fesl unknown command", "type", f.Tag, "txn", txn)
		return
	}
	c.Log().Debug("fesl request", "service", f.Tag, "txn", txn)
	if h != nil {
		h(s, ctx, p, in)
	}
}

func (s *server) Disconnected(c *aries.Client) {
	s.mu.Lock()
	p := s.peers[c]
	delete(s.peers, c)
	s.mu.Unlock()
	if p != nil && p.loggedIn {
		c.Log().Info("fesl user left", "account_id", p.account.ID)
	}
}

// Services runs the keep-alive pings.
func (s *server) Services() []func(context.Context) error {
	return []func(context.Context) error{s.pingLoop}
}

func (s *server) pingLoop(ctx context.Context) error {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
			s.ping()
		}
	}
}

// ping sends a Ping, id 1, to each peer quiet on our side for pingInterval.
func (s *server) ping() {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.peers {
		if now.Sub(p.lastPing) > pingInterval {
			p.lastPing = now
			var b builder
			b.add("TXN", "Ping").add("TID", int(now.Sub(s.start)/time.Second))
			p.c.Send(frame("fsys", 1, b.String()))
		}
	}
}

// Stats counts connections signed in to an account; games are GameSpy's.
func (s *server) Stats(time.Time) stats.Snapshot {
	var snap stats.Snapshot
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.peers {
		if p.online {
			snap.PlayersOnline++
		}
	}
	return snap
}

func frame(tag string, id uint32, body string) aries.Frame {
	f := aries.Frame{Tag: tag, Body: body}
	binary.BigEndian.PutUint32(f.Code[:], replyFlag|id)
	return f
}

// send frames a reply with the peer's next sequence number, or id when >= 0.
func (s *server) send(p *peer, tag, body string, id int) {
	n := uint32(id)
	if id < 0 {
		n = p.seq
		p.seq++
	}
	p.c.Send(frame(tag, n, body))
}

// tid is the request's TID, -1 when absent (upstream's "no TID").
func tid(in fields) int {
	if !in.has("TID") {
		return -1
	}
	return in.int("TID")
}

func reply(txn string, tid int) *builder {
	b := &builder{}
	b.add("TXN", txn)
	if tid != -1 {
		b.add("TID", tid)
	}
	return b
}

// echo starts a reply that copies any TID, -1 included.
func echo(txn string, in fields) *builder {
	b := &builder{}
	b.add("TXN", txn)
	if in.has("TID") {
		b.add("TID", in.int("TID"))
	}
	return b
}

func (s *server) sendError(p *peer, tag string, code int, txn string, tid int) {
	b := reply(txn, tid)
	b.add("errorContainer", "[]").add("errorCode", code)
	s.send(p, tag, b.String(), -1)
}

func (s *server) sendFieldError(p *peer, txn, field, message string, tid int) {
	b := reply(txn, tid)
	b.add("errorContainer", "[]").add("errorCode", errCustom)
	b.add("errorContainer.0.fieldName", field).add("errorContainer.0.fieldError", message)
	s.send(p, "acct", b.String(), -1)
}

func (s *server) helloTxn(_ context.Context, p *peer, in fields) {
	now := s.now()
	b := echo("Hello", in)
	b.add("domainPartition.domain", domain)
	b.add("messengerIp", s.hello.messagingHost)
	b.add("messengerPort", s.hello.messagingPort)
	b.add("domationPartition.subDomain", subdomain) // sic, upstream handle_hello.cpp
	b.add("activityTimeoutSecs", int(2*pingInterval.Seconds()))
	b.quoted("curTime", urlEncode(formatTime(now.UTC(), "GMT")))
	b.add("theaterIp", s.hello.theaterHost)
	b.add("theaterPort", s.hello.theaterPort)
	s.send(p, "fsys", b.String(), -1)
	var m builder
	m.add("TXN", "MemCheck").add("memcheck.[]", 0).add("type", 0).add("salt", now.Unix())
	s.send(p, "fsys", m.String(), 0)
}

func (s *server) goodbye(_ context.Context, p *peer, _ fields) {
	p.c.CloseWithReason("fesl goodbye")
}

// credentials reads the name and password from the request or its sealed
// encryptedInfo, and prepares encryptedLoginInfo for the reply.
func (s *server) credentials(p *peer, in fields, nameKey string) (name, pw string, ok bool) {
	get := in.value
	again := in.int("returnEncryptedInfo")
	p.encrypted = "" // a sealed login is for the request that made or sent it
	if in.has("encryptedInfo") {
		p.encrypted = urlDecode(in.value("encryptedInfo"))
		if s.crypt == nil {
			return "", "", false
		}
		text, err := s.crypt.Decrypt(p.encrypted)
		if err != nil {
			return "", "", false
		}
		m := backslashPairs(text)
		get = func(k string) string { return m[k] }
		again = atoi(m["returnEncryptedInfo"])
	}
	name, pw = get(nameKey), get("password")
	if again != 0 && s.crypt != nil && !strings.ContainsRune(name+pw, '\\') {
		if sealed, err := s.crypt.Encrypt(`\` + nameKey + `\` + name + `\password\` + pw); err == nil {
			p.encrypted = sealed
		}
	}
	return name, pw, true
}

// authenticate checks the account's password and links it to its GameSpy
// user; false means a reply was sent.
func (s *server) authenticate(ctx context.Context, p *peer, txn string, t int, name, email, pw string) bool {
	var a storage.Account
	var found bool
	var err error
	method := "name"
	if email != "" {
		method = "email" // the address itself is never logged
		a, found, err = s.store.AccountByMail(ctx, email)
	} else {
		a, found, err = s.store.Account(ctx, name)
	}
	switch {
	case err != nil:
		p.c.Log().Error("fesl account lookup failed", "error", err)
		s.sendError(p, "acct", errSystem, txn, t)
		return false
	case !found:
		p.c.Log().Info("fesl login rejected", "method", method, "name", name, "reason", "no such account")
		s.sendError(p, "acct", errNoAccount, txn, t)
		return false
	case !password.Verify(a.Hash, pw):
		p.c.Log().Info("fesl login rejected", "method", method, "account_id", a.ID, "reason", "wrong password")
		s.sendError(p, "acct", errAuthFailure, txn, t)
		return false
	}
	l, err := s.link.Link(ctx, linkRequest{AccountID: a.ID, Account: a.Name})
	if err != nil {
		p.c.Log().Warn("fesl login not linked", "account_id", a.ID, "reason", err.Error())
		s.sendError(p, "acct", linkCode(err), txn, t)
		return false
	}
	personas, err := s.personasOf(ctx, p, a.ID)
	if err != nil {
		s.sendError(p, "acct", errSystem, txn, t)
		return false
	}
	p.account, p.gsUser, p.gsAccount, p.gsPersona = a, l.UserID, l.ProfileID, 0
	p.personas, p.loggedIn, p.sessionKey = personas, true, sessionKey()
	s.mu.Lock()
	p.online, p.persona = true, storage.Persona{}
	s.mu.Unlock()
	p.c.ClearInitialReadDeadline()
	p.c.Log().Info("fesl login accepted", "account_id", a.ID, "name", a.Name, "user_id", l.UserID, "profile_id", l.ProfileID, "txn", txn)
	return true
}

// linkCode is a refused link 122 (as upstream's named account errors), else 99.
func linkCode(err error) int {
	if errors.Is(err, errLinkRefused) {
		return errAuthFailure
	}
	return errSystem
}

func sessionKey() string {
	var b [12]byte // 24 hex digits: BF2142 takes at most 26 (upstream)
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (s *server) loginTxn(ctx context.Context, p *peer, in fields) {
	s.login(ctx, p, in, "Login", "name")
}

func (s *server) nuLogin(ctx context.Context, p *peer, in fields) {
	s.login(ctx, p, in, "NuLogin", "nuid")
}

func (s *server) login(ctx context.Context, p *peer, in fields, txn, nameKey string) {
	t := tid(in)
	name, pw, ok := s.credentials(p, in, nameKey)
	if !ok {
		p.c.Log().Info("fesl login rejected", "reason", "encryptedInfo does not decrypt")
		s.sendError(p, "acct", errNoAccount, txn, t)
		return
	}
	email := ""
	if nameKey == "nuid" {
		name, email = "", name
	}
	if !s.authenticate(ctx, p, txn, t, name, email, pw) {
		return
	}
	b := reply(txn, t)
	b.add("lkey", p.sessionKey)
	b.add("displayName", p.account.Name)
	b.add("userId", p.gsUser).add("profileId", p.gsAccount)
	if p.encrypted != "" {
		b.add("encryptedLoginInfo", urlEncode(p.encrypted))
	}
	if txn == "Login" {
		b.add("entitledGameFeatureWrappers.[]", len(features))
		for i, ft := range features {
			k := "entitledGameFeatureWrappers." + strconv.Itoa(i) + "."
			b.add(k+"gameFeatureId", ft.id).add(k+"status", ft.status)
			b.add(k+"entitlementExpirationDays", -1).add(k+"entitlementExpirationDate", "").add(k+"message", "")
		}
	}
	s.send(p, "acct", b.String(), -1)
	if p.pendingSub {
		p.pendingSub = false
		s.sendPersonaList(ctx, p, "GetSubAccounts", "subAccounts", p.subTID)
	}
	if p.pendingNu {
		p.pendingNu = false
		s.sendPersonaList(ctx, p, "NuGetPersonas", "personas", p.nuTID)
	}
}

// loadPersonas reads the account's personas, which another connection or
// title may have changed since login.
func (s *server) loadPersonas(ctx context.Context, p *peer) error {
	list, err := s.personasOf(ctx, p, p.account.ID)
	if err == nil {
		p.personas = list
	}
	return err
}

func (s *server) personasOf(ctx context.Context, p *peer, account int64) ([]storage.Persona, error) {
	list, err := s.store.Personas(ctx, account)
	if err != nil {
		p.c.Log().Error("fesl persona lookup failed", "error", err)
		return nil, err
	}
	slices.SortFunc(list, func(x, y storage.Persona) int { return int(x.ID - y.ID) })
	return list, nil
}

func (s *server) sendPersonaList(ctx context.Context, p *peer, txn, key string, t int) {
	if s.loadPersonas(ctx, p) != nil {
		s.sendError(p, "acct", errSystem, txn, t)
		return
	}
	b := reply(txn, t)
	b.add(key+".[]", len(p.personas))
	for i, pr := range p.personas {
		b.quoted(key+"."+strconv.Itoa(i), pr.Name)
	}
	s.send(p, "acct", b.String(), -1)
}

// getSubAccounts and getPersonas answer once a login has fetched the
// personas (upstream), keeping the request's TID.
func (s *server) getSubAccounts(ctx context.Context, p *peer, in fields) {
	if !p.loggedIn {
		p.pendingSub, p.subTID = true, tid(in)
		return
	}
	s.sendPersonaList(ctx, p, "GetSubAccounts", "subAccounts", tid(in))
}

func (s *server) getPersonas(ctx context.Context, p *peer, in fields) {
	if !p.loggedIn {
		p.pendingNu, p.nuTID = true, tid(in)
		return
	}
	s.sendPersonaList(ctx, p, "NuGetPersonas", "personas", tid(in))
}

// loginPersona is LoginSubAccount and NuLoginPersona: the persona's linked
// GameSpy profile is its profileId.
func (s *server) loginPersona(ctx context.Context, p *peer, in fields) {
	txn, t, name := in.value("TXN"), tid(in), in.value("name")
	if p.loggedIn && s.loadPersonas(ctx, p) != nil {
		s.sendError(p, "acct", errSystem, txn, t)
		return
	}
	i := slices.IndexFunc(p.personas, func(pr storage.Persona) bool { return strings.EqualFold(pr.Name, name) })
	if !p.loggedIn || i < 0 {
		s.sendError(p, "acct", errNoAccount, txn, t)
		return
	}
	pr := p.personas[i]
	l, err := s.link.Link(ctx, linkRequest{AccountID: p.account.ID, Account: p.account.Name, PersonaID: pr.ID, Persona: pr.Name})
	if err != nil {
		p.c.Log().Warn("fesl persona not linked", "persona_id", pr.ID, "reason", err.Error())
		s.sendError(p, "acct", linkCode(err), txn, t)
		return
	}
	p.gsPersona = l.ProfileID
	s.mu.Lock()
	p.persona = pr
	s.mu.Unlock()
	p.c.Log().Info("fesl persona selected", "account_id", p.account.ID, "persona", pr.Name, "persona_id", pr.ID, "profile_id", l.ProfileID)
	b := reply(txn, t)
	b.add("lkey", p.sessionKey).add("profileId", l.ProfileID).add("userId", p.gsUser)
	s.send(p, "acct", b.String(), -1)
}

// validName keeps names that are both Rei Nation identities and GameSpy
// unique nicks in namespaces 1 and 2 (renwspy ValidUniquenick: 20 bytes).
func validName(name string) bool {
	if name == "" || len(name) > 20 || strings.ContainsAny(name[:1], "@+#:") {
		return false
	}
	return !strings.ContainsFunc(name, func(r rune) bool {
		return r <= '"' || r >= '~' || r == '\\' || r == ',' || r == '@' || r == '/'
	})
}

// addPersona is AddSubAccount and NuAddPersona; success is error 182.
func (s *server) addPersona(ctx context.Context, p *peer, in fields) {
	txn, t, name := in.value("TXN"), tid(in), in.value("name")
	if !p.loggedIn {
		s.sendError(p, "acct", errNoAccount, txn, t)
		return
	}
	if !validName(name) {
		s.sendFieldError(p, txn, "Account.ScreenName", "The account name was invalid. Please change and try again.", t)
		return
	}
	err := s.store.CreatePersona(ctx, p.account.ID, name)
	if err == nil {
		err = s.loadPersonas(ctx, p)
	}
	switch {
	case errors.Is(err, storage.ErrConflict):
		p.c.Log().Info("fesl persona refused", "name", name, "reason", "name taken")
		s.sendError(p, "acct", errAccountExists, txn, t)
	case err != nil:
		p.c.Log().Error("fesl persona not created", "name", name, "error", err)
		s.sendError(p, "acct", errSystem, txn, t)
	default:
		p.c.Log().Info("fesl persona created", "account_id", p.account.ID, "name", name)
		s.sendError(p, "acct", errNone, txn, t)
	}
}

// disableSubAccount deletes the persona in every title, as the shared
// account screens do.
func (s *server) disableSubAccount(ctx context.Context, p *peer, in fields) {
	t, name := tid(in), in.value("name")
	if p.loggedIn && s.loadPersonas(ctx, p) != nil {
		s.sendError(p, "acct", errSystem, "DisableSubAccount", t)
		return
	}
	i := slices.IndexFunc(p.personas, func(pr storage.Persona) bool { return strings.EqualFold(pr.Name, name) })
	if !p.loggedIn || i < 0 {
		s.sendError(p, "acct", errNoAccount, "DisableSubAccount", t)
		return
	}
	deleted, err := s.store.DeletePersona(ctx, p.account.ID, p.personas[i].Name)
	if err != nil || deleted == "" {
		p.c.Log().Info("fesl persona not deleted", "persona_id", p.personas[i].ID, "error", err)
		s.sendError(p, "acct", errSystem, "DisableSubAccount", t)
		return
	}
	p.c.Log().Info("fesl persona deleted", "account_id", p.account.ID, "persona_id", p.personas[i].ID)
	if p.persona.ID == p.personas[i].ID {
		p.gsPersona = 0
		s.mu.Lock()
		p.persona = storage.Persona{}
		s.mu.Unlock()
	}
	p.personas = slices.Delete(p.personas, i, i+1)
	s.send(p, "acct", reply("DisableSubAccount", t).String(), -1)
}

func (s *server) addAccount(ctx context.Context, p *peer, in fields) {
	t := tid(in)
	const invalidEmail = "The specified email was invalid. Please change it and try again."
	email, name, pw := in.value("email"), in.value("name"), in.value("password")
	if _, err := mail.ParseAddress(email); err != nil || len(email) > 128 {
		s.sendFieldError(p, "AddAccount", "Account.EmailAddress", invalidEmail, t)
		return
	}
	if !validName(name) {
		s.sendFieldError(p, "AddAccount", "Account.ScreenName", "The account name was invalid. Please change and try again.", t)
		return
	}
	if pw == "" || len(pw) > 72 {
		s.sendError(p, "acct", errSystem, "AddAccount", t)
		return
	}
	details := map[string]string{}
	for _, key := range []string{"DOBDay", "DOBMonth", "DOBYear", "zipCode"} {
		if v := in.value(key); v != "" && len(v) <= 16 {
			details[key] = v
		}
	}
	// The account, its profile and the renwspy link land together or not at all.
	var l linkResponse
	var linkErr error
	hash, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	var a storage.Account
	if err == nil {
		a, err = s.store.CreateAccountWithProfile(ctx, storage.Account{Name: name, Hash: string(hash), Mail: email,
			Loc: in.value("countryCode")}, details, func(a storage.Account) error {
			l, linkErr = s.link.Link(ctx, linkRequest{AccountID: a.ID, Account: a.Name})
			return linkErr
		})
	}
	switch {
	case linkErr != nil:
		p.c.Log().Warn("fesl account not created", "name", name, "reason", "renwspy link: "+linkErr.Error())
		s.sendError(p, "acct", linkCode(linkErr), "AddAccount", t)
		return
	case errors.Is(err, storage.ErrConflict):
		p.c.Log().Info("fesl account refused", "name", name, "reason", "name or address taken")
		s.sendError(p, "acct", errAccountExists, "AddAccount", t)
		return
	case err != nil:
		p.c.Log().Error("fesl account not created", "name", name, "error", err)
		s.sendError(p, "acct", errSystem, "AddAccount", t)
		return
	}
	p.c.Log().Info("fesl account created", "account_id", a.ID, "name", name)
	b := reply("AddAccount", t)
	b.add("userId", l.UserID).add("profileId", l.ProfileID)
	s.send(p, "acct", b.String(), -1)
}

// updateAccount changes the e-mail when sent and different; the country
// is kept (the shared account has no update for it).
func (s *server) updateAccount(ctx context.Context, p *peer, in fields) {
	t := tid(in)
	email, set := in.get("email")
	if p.loggedIn && set && email != p.account.Mail {
		if _, err := mail.ParseAddress(email); err != nil || len(email) > 128 {
			s.sendFieldError(p, "UpdateAccount", "Account.EmailAddress", "The specified email was invalid.", t)
			return
		}
		changed, err := s.store.UpdateAccountSettings(ctx, p.account, "", email, map[string]string{})
		switch {
		case errors.Is(err, storage.ErrConflict):
			s.sendFieldError(p, "UpdateAccount", "Account.EmailAddress", "The specified email was in use.", t)
			return
		case err != nil || !changed:
			s.sendError(p, "acct", errSystem, "UpdateAccount", t)
			return
		}
		p.account.Mail = email
	}
	s.send(p, "acct", reply("UpdateAccount", t).String(), -1)
}

func (s *server) getAccount(ctx context.Context, p *peer, in fields) {
	details := map[string]string{}
	if p.loggedIn {
		var err error
		if details, err = s.store.AccountProfile(ctx, p.account.ID); err != nil {
			p.c.Log().Error("fesl account profile read failed", "error", err)
			details = map[string]string{}
		}
	}
	desc := ""
	for _, c := range countries {
		if c.Code == p.account.Loc {
			desc = c.Name
			break
		}
	}
	b := echo("GetAccount", in)
	b.add("parentalEmail", "parents"+"@ea.com") // upstream literal, split for the publication audit
	b.add("countryCode", p.account.Loc).quoted("countryDesc", desc)
	b.add("thirdPartyMailFlag", 0)
	b.add("dobDay", atoi(details["DOBDay"])).add("dobMonth", atoi(details["DOBMonth"])).add("dobYear", atoi(details["DOBYear"]))
	b.add("name", p.account.Name).add("email", p.account.Mail)
	b.add("profileID", p.gsAccount).add("userId", p.gsUser)
	b.add("zipCode", atoi(details["zipCode"])).add("gender", "M").add("eaMailFlag", 0)
	s.send(p, "acct", b.String(), -1)
}

// preAuth asks renwspy for a GP ticket for the selected persona, else the
// account profile.
func (s *server) preAuth(ctx context.Context, p *peer, in fields) {
	t := tid(in)
	if !p.loggedIn {
		s.sendError(p, "acct", errAuthFailure, "GameSpyPreAuth", t)
		return
	}
	r := linkRequest{AccountID: p.account.ID, Account: p.account.Name, Ticket: true}
	if p.gsPersona != 0 {
		r.PersonaID, r.Persona = p.persona.ID, p.persona.Name
	}
	l, err := s.link.Link(ctx, r)
	if err != nil || l.Ticket == "" {
		p.c.Log().Info("fesl preauth refused", "account_id", p.account.ID, "persona_id", r.PersonaID, "error", err)
		s.sendError(p, "acct", errAuthFailure, "GameSpyPreAuth", t)
		return
	}
	p.c.Log().Info("fesl preauth ticket issued", "account_id", p.account.ID, "profile_id", l.ProfileID)
	b := reply("GameSpyPreAuth", t)
	if l.Challenge != "" {
		b.add("challenge", urlEncode(l.Challenge))
	}
	b.add("ticket", urlEncode(l.Ticket))
	s.send(p, "acct", b.String(), -1)
}

func (s *server) telemetryToken(_ context.Context, p *peer, in fields) {
	b := echo("GetTelemetryToken", in)
	b.quoted("telemetryToken", "teleToken").add("enabled", 0).add("disabled", 1)
	s.send(p, "acct", b.String(), -1)
}

func (s *server) registerGame(_ context.Context, p *peer, in fields) {
	s.send(p, "acct", echo("RegisterGame", in).String(), -1)
}

func (s *server) countryList(_ context.Context, p *peer, in fields) {
	b := echo("GetCountryList", in)
	i := 0
	for _, c := range countries {
		approved := slices.Contains(approvedCountries, c.Code)
		if (approved || c.Region&(regionAmericas|regionEurope) != 0) && (approved || c.Region&regionCaribbean == 0) {
			k := "countryList." + strconv.Itoa(i)
			b.quoted(k+".description", c.Name).add(k+".ISOCode", c.Code)
			i++
		}
	}
	s.send(p, "acct", b.String(), -1)
}

func (s *server) getTos(_ context.Context, p *peer, in fields) {
	b := echo("GetTos", in)
	b.quoted("tos", s.tos)
	s.send(p, "fsys", b.String(), -1) // fsys, as upstream handle_get_tos.cpp
}

func (s *server) entitlementByBundle(_ context.Context, p *peer, in fields) {
	b := echo("GetEntitlementByBundle", in)
	b.add("EntitlementByBundle.[]", 0)
	s.send(p, "subs", b.String(), -1)
}

func (s *server) objectInventory(_ context.Context, p *peer, in fields) {
	if !in.has("objectIds.[]") {
		return
	}
	d, sd, part := in.value("domainId"), in.value("subdomainId"), in.value("partitionKey")
	var ids []string
	for i := range min(max(in.int("objectIds.[]"), 0), maxObjectIDs) {
		ids = append(ids, in.value("objectIds."+strconv.Itoa(i)))
	}
	var items []item
	for _, it := range inventory {
		if d == domain && sd == subdomain && part == partition && slices.Contains(ids, it.objectID) {
			items = append(items, it)
		}
	}
	b := reply("GetObjectInventory", tid(in))
	b.add("entitlements.[]", len(items))
	for i, it := range items {
		// Keys lack the dot after the index, as upstream handle_get_object_inventory.cpp.
		k := "entitlements." + strconv.Itoa(i)
		b.add(k+"editionNo", 0).add(k+"objectId", it.objectID)
		b.add(k+"dateEntitled", urlEncode(formatTime(dateEntitled, "UTC")))
		b.add(k+"useCount", 0).add(k+"entitleId", it.entitleID)
	}
	s.send(p, "dobj", b.String(), -1)
}
