// Package tsbo implements the Online Weekend lobby of The Sims Bustin' Out
// (US PS2, SLUS-20842). Field choices follow breakin-in; see
// docs/games/tsbo/online-map.md.
package tsbo

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/game"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"

	"golang.org/x/crypto/bcrypt"
)

const (
	gameKey = "tsbo"
	// lobbyPort serves the directory and, because @dir names it, the lobby too.
	lobbyPort = uint16(11100)
)

func Definition() title.Definition {
	return title.Definition{
		Info:     game.Info{Key: gameKey, Name: "The Sims Bustin' Out", Platform: "PS2", TCPPort: lobbyPort, UDP: []uint16{relayPort, voicePort}},
		Services: title.Services{Demangler: true},
		New: func(env title.Env) title.Runtime {
			l := &lobby{env: env, players: make(map[*aries.Client]*player), online: make(map[string]*player),
				rooms: initialRooms(), sessions: make(map[string]*peerSession)}
			l.accounts, _ = env.Store.(storage.AccountManagementStore)
			if env.Demangler != nil {
				l.demangler = env.Demangler
			}
			if env.UDP[relayPort] != nil && env.UDP[voicePort] != nil && env.PublicIP.Is4() {
				l.relay = newRelay(env.Relay, netip.AddrPortFrom(env.PublicIP, relayPort),
					env.UDP[relayPort], env.UDP[voicePort])
			}
			return l
		},
	}
}

// sessionDemangler is what a session handoff needs from the shared demangler.
type sessionDemangler interface {
	Admit(id string, host, guest netip.Addr, expires time.Time) (func(), bool)
	AdmitVia(id string, host, guest netip.Addr, expires time.Time, via netip.AddrPort) (func(), bool)
}

type lobby struct {
	env title.Env
	// mu guards players, online, rooms and every player's lobby fields.
	mu      sync.Mutex
	players map[*aries.Client]*player
	online  map[string]*player // by lowercased persona
	rooms   []*room
	// sessions holds each persona's latest handoff, which outlives its lobby socket.
	sessions    map[string]*peerSession
	nextSession int
	demangler   sessionDemangler
	relay       *relay
	accounts    storage.AccountManagementStore
	// identityMu serializes persona selection and deletion.
	identityMu sync.Mutex
}

type player struct {
	client    *aries.Client
	account   storage.Account
	persona   string
	personaID int64
	room      *room
	auxi      string
	reported  netip.Addr // a private LAN address from addr, if the console sent one
	pending   challenge
}

func (l *lobby) Services() []service.Runner {
	if l.relay == nil {
		return nil
	}
	return l.relay.runners()
}

func (l *lobby) Handle(ctx context.Context, c *aries.Client, f aries.Frame) {
	fields := f.Fields()
	switch f.Tag {
	case "~png":
		return
	case "@dir":
		var sess [4]byte
		var mask [16]byte
		rand.Read(sess[:])
		rand.Read(mask[:])
		c.Send(aries.Reply("@dir", map[string]string{
			"ADDR": l.env.PublicIP.String(), "PORT": strconv.Itoa(int(lobbyPort)),
			"SESS": strconv.FormatUint(uint64(sess[0])<<24|uint64(sess[1])<<16|uint64(sess[2])<<8|uint64(sess[3]), 10),
			"MASK": hex.EncodeToString(mask[:]),
		}))
		return
	case "skey":
		c.Send(aries.Reply("skey", map[string]string{"SKEY": "$" + aries.SSC2Key}))
		return
	case "acct":
		l.createAccount(ctx, c, fields)
		return
	case "sele":
		c.Send(aries.Reply("sele", map[string]string{
			"GAMES": "1", "ROOMS": "1", "USERS": "1", "MESGS": "1", "RANKS": "0", "MORE": "1", "SLOTS": "36",
		}))
		return
	}
	l.mu.Lock()
	p := l.players[c]
	if p == nil {
		p = &player{client: c}
		l.players[c] = p
	}
	l.mu.Unlock()
	switch f.Tag {
	case "addr":
		// breakin-in never answers addr. Keep a private address for peers behind one NAT.
		if addr, err := netip.ParseAddr(fields["ADDR"]); err == nil && addr.Is4() && addr.IsPrivate() {
			l.mu.Lock()
			p.reported = addr
			l.mu.Unlock()
		}
	case "auth":
		l.authenticate(ctx, p, fields)
	case "cper":
		l.createPersona(ctx, p, fields)
	case "dper":
		l.deletePersona(ctx, p, fields)
	case "pers":
		l.selectPersona(ctx, p, fields)
	default:
		l.mu.Lock()
		route := l.handleLobby(p, f.Tag, fields)
		l.mu.Unlock()
		route.log(l.env.Log)
	}
}

func (l *lobby) Disconnected(c *aries.Client) {
	l.mu.Lock()
	defer l.mu.Unlock()
	p := l.players[c]
	if p == nil {
		return
	}
	if p.persona != "" {
		l.env.Log.Info("Bustin' Out lobby socket closed", "lobby_connection", c.ID(), "reason", c.CloseReason())
	}
	l.leave(p)
	if key := strings.ToLower(p.persona); key != "" && l.online[key] == p {
		delete(l.online, key)
	}
	delete(l.players, c)
}

var (
	accountName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,32}$`)
	// breakin-in accepts letters, digits and spaces; names are shared by every title.
	personaName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ]{1,15}$`)
	locale      = regexp.MustCompile(`^[A-Za-z]{2,8}$`)
)

func nameValue(s string) string {
	return strings.TrimSpace(strings.Trim(s, "\""))
}

func wireText(s string, maxLen int) bool {
	return len(s) <= maxLen && !strings.ContainsAny(s, "\x00\r\n\t")
}

// wireTime is the lobby's date format, as breakin-in sends it.
func wireTime(t time.Time) string {
	t = t.UTC()
	return fmt.Sprintf("%d.%d.%d %02d:%02d:%02d", t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second())
}

// personaList joins names unquoted; the client accepts spaces without quotes.
func personaList(personas []storage.Persona) string {
	names := make([]string, 0, len(personas))
	for _, persona := range personas {
		names = append(names, persona.Name)
	}
	return strings.Join(names, ",")
}

func (l *lobby) createAccount(ctx context.Context, c *aries.Client, f map[string]string) {
	name := nameValue(f["NAME"])
	if !accountName.MatchString(name) {
		c.Send(aries.Reply("acctimst", nil))
		return
	}
	password, err := aries.DecodePassword(f["PASS"])
	if err != nil {
		c.Send(aries.Reply("acctpass", nil))
		return
	}
	mail := nameValue(f["MAIL"])
	if !wireText(mail, 128) {
		c.Send(aries.Reply("acctmail", nil))
		return
	}
	loc := f["LANG"] + f["FROM"]
	if !locale.MatchString(loc) {
		loc = "enUS"
	}
	hash, err := bcrypt.GenerateFromPassword(password, bcrypt.DefaultCost)
	if err != nil {
		l.storeFailure(c, "acct", err)
		return
	}
	if err := l.env.Store.CreateAccount(ctx, storage.Account{Name: name, Hash: string(hash), Mail: mail, Loc: loc}); err != nil {
		if errors.Is(err, storage.ErrConflict) {
			c.Send(aries.Reply("acctdupl", nil))
		} else {
			l.storeFailure(c, "acct", err)
		}
		return
	}
	c.Send(aries.Reply("acct", map[string]string{"NAME": name, "PERSONAS": "", "AGE": "24"}))
}

func (l *lobby) authenticate(ctx context.Context, p *player, f map[string]string) {
	name := nameValue(f["NAME"])
	pw, err := aries.DecodePassword(f["PASS"])
	if err != nil || !accountName.MatchString(name) {
		p.client.Send(aries.Reply("authpass", nil))
		return
	}
	a, ok, err := l.env.Store.Account(ctx, name)
	if err != nil {
		l.storeFailure(p.client, "auth", err)
		return
	}
	if !ok {
		p.client.Send(aries.Reply("authimst", nil))
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(a.Hash), pw) != nil {
		p.client.Send(aries.Reply("authpass", nil))
		return
	}
	personas, err := l.env.Store.Personas(ctx, a.ID)
	if err != nil {
		l.storeFailure(p.client, "auth", err)
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	// A sign-in that another connection replaced while storage ran must not close it in turn.
	if p.client.Closed() {
		return
	}
	if p.account.ID != 0 && p.account.ID != a.ID {
		p.client.Send(aries.Reply("authpass", nil))
		return
	}
	// One lobby session per account, as breakin-in enforces at sign-in.
	for _, other := range l.players {
		if other != p && other.account.ID == a.ID {
			l.leave(other)
			if key := strings.ToLower(other.persona); key != "" && l.online[key] == other {
				delete(l.online, key)
			}
			other.client.CloseWithReason("replaced by lobby sign-in")
		}
	}
	p.account = a
	lang, from := "en", "US"
	if len(a.Loc) == 4 {
		lang, from = a.Loc[:2], a.Loc[2:]
	}
	p.client.Send(aries.Reply("auth", map[string]string{
		"TOS": "1", "NAME": a.Name, "MAIL": a.Mail, "BORN": "19800101", "GEND": "M", "FROM": from, "LANG": lang,
		"SPAM": "NN", "PERSONAS": personaList(personas), "LAST": wireTime(time.Now()),
	}))
	l.env.Log.Info("Bustin' Out account signed in", "lobby_connection", p.client.ID())
	for _, r := range l.rooms {
		p.client.Send(roomInfo(r))
	}
}

func (l *lobby) createPersona(ctx context.Context, p *player, f map[string]string) {
	l.mu.Lock()
	account := p.account
	l.mu.Unlock()
	if account.ID == 0 {
		p.client.Send(aries.Reply("cperimst", nil))
		return
	}
	name := nameValue(f["PERS"])
	if !personaName.MatchString(name) {
		p.client.Send(aries.Reply("cperimst", nil))
		return
	}
	if err := l.env.Store.CreatePersona(ctx, account.ID, name); err != nil {
		if errors.Is(err, storage.ErrConflict) {
			p.client.Send(aries.Reply("cperdupl", nil))
		} else {
			l.storeFailure(p.client, "cper", err)
		}
		return
	}
	p.client.Send(aries.Reply("cper", map[string]string{"NAME": account.Name, "PERS": name}))
}

func (l *lobby) deletePersona(ctx context.Context, p *player, f map[string]string) {
	l.mu.Lock()
	account, current := p.account, p.persona
	l.mu.Unlock()
	name := nameValue(f["PERS"])
	if account.ID == 0 || l.accounts == nil || strings.EqualFold(name, current) {
		p.client.Send(aries.Reply("dperimst", nil))
		return
	}
	l.identityMu.Lock()
	defer l.identityMu.Unlock()
	deleted, err := l.accounts.DeletePersona(ctx, account.ID, name)
	if err != nil {
		l.storeFailure(p.client, "dper", err)
		return
	}
	if deleted == "" {
		p.client.Send(aries.Reply("dperimst", nil))
		return
	}
	p.client.Send(aries.Reply("dper", map[string]string{"NAME": account.Name, "PERS": deleted}))
}

func (l *lobby) selectPersona(ctx context.Context, p *player, f map[string]string) {
	l.mu.Lock()
	account := p.account
	l.mu.Unlock()
	if account.ID == 0 {
		p.client.Send(aries.Reply("persimst", nil))
		return
	}
	name := nameValue(f["PERS"])
	l.identityMu.Lock()
	defer l.identityMu.Unlock()
	personas, err := l.env.Store.Personas(ctx, account.ID)
	if err != nil {
		l.storeFailure(p.client, "pers", err)
		return
	}
	for _, owned := range personas {
		if strings.EqualFold(owned.Name, name) {
			l.enterLobby(p, owned)
			return
		}
	}
	p.client.Send(aries.Reply("persimst", nil))
}

func (l *lobby) enterLobby(p *player, persona storage.Persona) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if p.client.Closed() {
		return
	}
	if p.persona != "" && !strings.EqualFold(p.persona, persona.Name) {
		l.leave(p)
		if key := strings.ToLower(p.persona); l.online[key] == p {
			delete(l.online, key)
		}
	}
	key := strings.ToLower(persona.Name)
	if prior := l.online[key]; prior != nil && prior != p {
		l.leave(prior)
		delete(l.online, key)
		prior.client.CloseWithReason("replaced by lobby sign-in")
	}
	p.persona, p.personaID = persona.Name, persona.ID
	l.online[key] = p
	// Signing in on a socket other than the one that got +ses means the visit is over.
	if s := l.sessions[key]; s != nil {
		for i, name := range s.personas {
			if name == key && s.clients[i] != p.client {
				s.ended = true
			}
		}
	}
	var token [16]byte
	rand.Read(token[:])
	now := wireTime(time.Now())
	p.client.Send(aries.Reply("pers", map[string]string{
		"NAME": p.account.Name, "PERS": persona.Name, "LAST": now, "PLAST": now, "LKEY": hex.EncodeToString(token[:]),
	}))
}

func (l *lobby) storeFailure(c *aries.Client, tag string, err error) {
	// Database errors can include query parameters. Keep them out of normal logs.
	l.env.Log.Warn("identity operation failed", "command", tag, "error_type", fmt.Sprintf("%T", err))
	c.Send(aries.Reply(tag+"fail", nil))
}
