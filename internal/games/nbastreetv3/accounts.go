package nbastreetv3

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/password"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"

	"golang.org/x/crypto/bcrypt"
)

// Account and persona rules follow the NASCAR adapter until the retail limits are traced.
var (
	accountName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,32}$`)
	personaName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9 ]{2,11}$`)
	locale      = regexp.MustCompile(`^[A-Za-z]{2,8}$`)
)

// sharedPersona admits every name that some title can create, such as A_B from TSFP.
func sharedPersona(name string) bool {
	return name != "" && len(name) <= 32 && name == strings.TrimSpace(name) && !strings.ContainsFunc(name, func(r rune) bool {
		return r < ' ' || r > '~' || r == '@' || r == '/'
	})
}

func nameValue(s string) string {
	return strings.TrimSpace(strings.Trim(s, "\""))
}

// personaValue is nameValue for a persona, in which the disc sends characters such as = and : as %xx (0x4e25b8).
func personaValue(s string) string {
	s = nameValue(s)
	if plain, err := url.PathUnescape(s); err == nil && sharedPersona(plain) {
		return plain
	}
	return s
}

// personaEscape keeps a name in one piece in PERSONAS. The disc ends the list at a closing
// quote and splits it at commas before it decodes %xx (0x4e3390).
var personaEscape = strings.NewReplacer("%", "%25", ",", "%2c", `"`, "%22", " ", "%20")

func wireText(s string, maxLen int) bool {
	return len(s) <= maxLen && !strings.ContainsAny(s, "\x00\r\n\t")
}

func (l *lobby) createAccount(ctx context.Context, c *aries.Client, f map[string]string) {
	name := nameValue(f["NAME"])
	if !accountName.MatchString(name) {
		c.Send(aries.Reply("acctimst", nil))
		return
	}
	pw, err := aries.DecodePassword(f["PASS"])
	if err != nil {
		c.Send(aries.Reply("acctpass", nil))
		return
	}
	mail := nameValue(f["MAIL"])
	if !wireText(mail, 128) {
		c.Send(aries.Reply("acctmail", nil))
		return
	}
	loc := f["LOC"]
	if !locale.MatchString(loc) {
		if loc = f["LANG"] + f["FROM"]; !locale.MatchString(loc) {
			loc = "enUS"
		}
	}
	hash, err := bcrypt.GenerateFromPassword(pw, bcrypt.DefaultCost)
	if err != nil {
		l.storeFailure(c, "acct", err)
		return
	}
	account := storage.Account{Name: name, Hash: string(hash), Mail: mail, Loc: loc}
	if creator, ok := l.env.Store.(storage.AccountCreator); ok {
		_, err = creator.CreateAccountWithProfile(ctx, account, mailChoices(f["SPAM"]), func(storage.Account) error { return nil })
	} else {
		err = l.env.Store.CreateAccount(ctx, account)
	}
	if err != nil {
		if errors.Is(err, storage.ErrConflict) {
			c.Send(aries.Reply("acctdupl", nil))
		} else {
			l.storeFailure(c, "acct", err)
		}
		return
	}
	c.Send(aries.Reply("acct", nil))
}

func (l *lobby) authenticate(ctx context.Context, p *player, f map[string]string) {
	name := nameValue(f["NAME"])
	pw, err := aries.DecodePassword(f["PASS"])
	if err != nil || !accountName.MatchString(name) {
		p.client.Log().Info("sign-in refused", "reply", "authpass", "reason", "password or name not decodable")
		p.client.Send(aries.Reply("authpass", nil))
		return
	}
	a, ok, err := l.env.Store.Account(ctx, name)
	if err != nil {
		l.storeFailure(p.client, "auth", err)
		return
	}
	if !ok {
		p.client.Log().Info("sign-in refused", "reply", "authimst", "reason", "no such account")
		p.client.Send(aries.Reply("authimst", nil))
		return
	}
	if !password.Verify(a.Hash, string(pw)) && !l.useRecoveryPassword(ctx, &a, pw) {
		p.client.Log().Info("sign-in refused", "reply", "authpass", "reason", "wrong password")
		p.client.Send(aries.Reply("authpass", nil))
		return
	}
	personas, err := l.env.Store.Personas(ctx, a.ID)
	if err != nil {
		l.storeFailure(p.client, "auth", err)
		return
	}
	choices := l.savedMailChoices(ctx, a.ID)
	l.mu.Lock()
	defer l.mu.Unlock()
	// One lobby socket belongs to one account, as on NASCAR.
	if p.account.ID != 0 && p.account.ID != a.ID {
		p.client.Send(aries.Reply("authpass", nil))
		return
	}
	p.account = a
	names := make([]string, 0, len(personas))
	for _, persona := range personas {
		names = append(names, personaEscape.Replace(persona.Name))
	}
	p.client.Send(aries.Reply("auth", map[string]string{
		"NAME": a.Name, "ADDR": p.client.Addr().String(), "PERSONAS": strings.Join(names, ","),
		"LOC": a.Loc, "MAIL": a.Mail, "SPAM": choices, "TOS": "1",
	}))
}

func (l *lobby) createPersona(ctx context.Context, p *player, f map[string]string) {
	if p.account.ID == 0 {
		p.client.Send(aries.Reply("cpermaut", nil))
		return
	}
	name := nameValue(f["PERS"])
	if !personaName.MatchString(name) {
		p.client.Send(aries.Reply("cperiper", nil))
		return
	}
	if err := l.env.Store.CreatePersona(ctx, p.account.ID, name); err != nil {
		if errors.Is(err, storage.ErrConflict) {
			p.client.Send(aries.Reply("cperdupl", nil))
		} else {
			l.storeFailure(p.client, "cper", err)
		}
		return
	}
	p.lastMade = name
	p.client.Send(aries.Reply("cper", nil))
}

func (l *lobby) deletePersona(ctx context.Context, p *player, field string) {
	if p.account.ID == 0 || l.accounts == nil {
		p.client.Send(aries.Reply("dpermaut", nil))
		return
	}
	name := personaValue(field)
	if !sharedPersona(name) {
		p.client.Send(aries.Reply("dperiper", nil))
		return
	}
	l.identityMu.Lock()
	defer l.identityMu.Unlock()
	deleted, err := l.accounts.DeletePersona(ctx, p.account.ID, name)
	if err != nil {
		l.storeFailure(p.client, "dper", err)
		return
	}
	if deleted == "" {
		p.client.Send(aries.Reply("dperiper", nil))
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if p.lastMade == deleted {
		p.lastMade = ""
	}
	if l.friends != nil {
		l.friends.personaDeleted(deleted)
	}
	key := strings.ToLower(deleted)
	if selected := l.online[key]; selected != nil {
		l.releasePersona(selected)
		if selected != p {
			selected.client.CloseWithReason("persona deleted")
		}
	}
	p.client.Send(aries.Reply("dper", nil))
}

func (l *lobby) selectPersona(ctx context.Context, p *player, field string) {
	if p.account.ID == 0 {
		p.client.Send(aries.Reply("persmaut", nil))
		return
	}
	name := personaValue(field)
	if name == "" {
		name = p.lastMade
	}
	l.identityMu.Lock()
	defer l.identityMu.Unlock()
	personas, err := l.env.Store.Personas(ctx, p.account.ID)
	if err != nil {
		l.storeFailure(p.client, "pers", err)
		return
	}
	for _, owned := range personas {
		if strings.EqualFold(owned.Name, name) {
			// A result saved during sign-in must not leave the old totals behind.
			l.resultMu.Lock()
			defer l.resultMu.Unlock()
			saved, err := l.numbers(ctx, owned.ID)
			if err != nil {
				l.env.Log.Warn("could not load record", "error_type", fmt.Sprintf("%T", err))
			}
			l.enterLobby(p, owned, recordText(saved))
			return
		}
	}
	p.client.Send(aries.Reply("persmaut", nil))
}

// releasePersona signs a persona out while its court and game still know it by name and ID.
func (l *lobby) releasePersona(p *player) {
	l.dropFromGame(p)
	l.leaveRoom(p)
	if key := strings.ToLower(p.persona); l.online[key] == p {
		delete(l.online, key)
	}
	p.persona, p.personaID, p.lkey = "", 0, ""
}

// messengerKey is the same at every sign-in, also after a server restart, until the password
// changes. The disc keeps the key from Select Persona when its lobby reconnects (0x350c40).
func messengerKey(a storage.Account, persona int64) string {
	mac := hmac.New(sha256.New, []byte(a.Hash)) // Salted, so the key gives nothing away about the password.
	fmt.Fprintf(mac, "%s Messenger key %d", gameKey, persona)
	return hex.EncodeToString(mac.Sum(nil))
}

func (l *lobby) enterLobby(p *player, identity storage.Persona, record string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	key := strings.ToLower(identity.Name)
	if prior := l.online[key]; prior != nil && prior != p {
		l.releasePersona(prior)
		prior.client.CloseWithReason("replaced by lobby sign-in")
	}
	if p.persona != "" && p.personaID != identity.ID {
		l.releasePersona(p)
	}
	if p.personaID != identity.ID || p.lkey == "" {
		p.lkey = messengerKey(p.account, identity.ID)
		p.client.Log().Info("lobby signed in", "persona", identity.Name, "persona_id", identity.ID)
	}
	p.persona, p.personaID, p.record = identity.Name, identity.ID, record
	if m := l.started[identity.ID]; m != nil {
		m.ended = true
	}
	l.online[key] = p
	addr := p.client.Addr().String()
	p.client.Send(aries.Reply("pers", map[string]string{
		"PERS": identity.Name, "LKEY": p.lkey, "LOC": p.account.Loc, "A": addr, "LA": addr, "IDLE": "100000",
	}))
}
