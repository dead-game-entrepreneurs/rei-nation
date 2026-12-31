package nbastreetv3

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"strings"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/password"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"

	"golang.org/x/crypto/bcrypt"
)

// accountDetails fills the Edit My Account form, which sends user NAME=<account> (0x4de680)
// and reads NAME, MAIL and SPAM. Only the account's own connection may see its email address.
func (l *lobby) accountDetails(ctx context.Context, p *player, field string) {
	if p.account.ID == 0 || !strings.EqualFold(nameValue(field), p.account.Name) {
		p.client.Send(aries.Reply("userimst", nil))
		return
	}
	// Read it again, because edit may have changed the address since sign-in.
	a, found, err := l.env.Store.Account(ctx, p.account.Name)
	if err != nil {
		l.storeFailure(p.client, "user", err)
		return
	}
	if !found || a.ID != p.account.ID {
		p.client.Send(aries.Reply("userimst", nil))
		return
	}
	p.client.Send(aries.Reply("user", map[string]string{"NAME": a.Name, "MAIL": a.Mail, "SPAM": l.savedMailChoices(ctx, a.ID)}))
}

// mailFlags are the shared profile fields behind the two letters of SPAM: mail from EA,
// then mail from its partners (0x34d00c). GoldenEye's account screen uses the same ones.
var mailFlags = [2]string{"eaMailFlag", "thirdPartyMailFlag"}

func mailChoices(field string) map[string]string {
	details := map[string]string{} // Never nil, which the profile would store as JSON null.
	spam := nameValue(field)
	if len(spam) != len(mailFlags) || strings.Trim(spam, "YN") != "" {
		return details
	}
	for i, key := range mailFlags {
		details[key] = "0"
		if spam[i] == 'Y' {
			details[key] = "1"
		}
	}
	return details
}

func (l *lobby) savedMailChoices(ctx context.Context, id int64) string {
	spam := []byte("NN")
	if l.profiles == nil {
		return string(spam)
	}
	details, err := l.profiles.AccountProfile(ctx, id)
	if err != nil {
		l.env.Log.Warn("could not load mail choices", "account_id", id, "error_type", fmt.Sprintf("%T", err))
	}
	for i, key := range mailFlags {
		if details[key] == "1" {
			spam[i] = 'Y'
		}
	}
	return string(spam)
}

// editPassword reads PASS and CHNG in edit. The disc encodes passwords only in auth, acct
// and pass (0x4d7778), so these are plain text with %xx escapes (0x4e25b8).
func editPassword(field string) ([]byte, error) {
	if len(field) >= 2 && field[0] == '"' && field[len(field)-1] == '"' {
		field = field[1 : len(field)-1]
	}
	password, err := url.PathUnescape(field)
	// Sign-in reads at most 30 characters (0x4d77f0), so a longer one could never match.
	if err != nil || len(password) == 0 || len(password) > 30 {
		return nil, errors.New("invalid password field")
	}
	for i := range len(password) {
		if password[i] < ' ' || password[i] > '~' {
			return nil, errors.New("invalid password character")
		}
	}
	return []byte(password), nil
}

// Edit Account and recovery follow the NASCAR adapter, apart from the plain passwords.
// edit has NAME, PASS, CHNG and MAIL, and lost has MAIL or NAME (0x34dfd4, 0x4de1c0).
func (l *lobby) editAccount(ctx context.Context, p *player, f map[string]string) {
	name := nameValue(f["NAME"])
	current, err := editPassword(f["PASS"])
	if l.profiles == nil || !accountName.MatchString(name) || err != nil {
		p.client.Send(aries.Reply("editpass", nil))
		return
	}
	a, found, err := l.env.Store.Account(ctx, name)
	if err != nil {
		l.storeFailure(p.client, "edit", err)
		return
	}
	if !found || !password.Verify(a.Hash, string(current)) {
		p.client.Send(aries.Reply("editpass", nil))
		return
	}

	address := nameValue(f["MAIL"])
	if address != "" && !recoveryAddress(address) {
		p.client.Send(aries.Reply("editmail", nil))
		return
	}
	hash := a.Hash
	if replacement := f["CHNG"]; replacement != "" {
		chosen, err := editPassword(replacement)
		if err != nil {
			p.client.Send(aries.Reply("editpass", nil))
			return
		}
		if string(chosen) != string(current) {
			next, err := bcrypt.GenerateFromPassword(chosen, bcrypt.DefaultCost)
			if err != nil {
				l.storeFailure(p.client, "edit", err)
				return
			}
			hash = string(next)
		}
	}
	changed, err := l.profiles.UpdateAccountSettings(ctx, a, hash, address, mailChoices(f["SPAM"]))
	switch {
	case errors.Is(err, storage.ErrConflict):
		p.client.Send(aries.Reply("editmail", nil))
	case err != nil:
		l.storeFailure(p.client, "edit", err)
	case !changed:
		p.client.Send(aries.Reply("editpass", nil))
	default:
		l.mu.Lock()
		if p.account.ID == a.ID {
			p.account.Hash = hash // messengerKey must give the same key at the next sign-in.
		}
		l.mu.Unlock()
		p.client.Send(aries.Reply("edit", nil))
	}
}

func recoveryAddress(s string) bool {
	if !wireText(s, 128) || strings.ContainsAny(s, "<> ,;") {
		return false
	}
	for i := range len(s) {
		if s[i] < '!' || s[i] > '~' {
			return false
		}
	}
	address, err := mail.ParseAddress(s)
	return err == nil && address.Address == s
}

func (l *lobby) recoverAccount(ctx context.Context, p *player, f map[string]string) {
	if l.accounts == nil || l.env.SendRecoveryMail == nil {
		p.client.Send(aries.Reply("lostneml", nil))
		return
	}
	// Both recovery forms use the same response regardless of account existence.
	defer p.client.Send(aries.Reply("lost", nil))
	address, name := nameValue(f["MAIL"]), nameValue(f["NAME"])
	var a storage.Account
	var found bool
	var err error
	switch {
	case address != "" && name == "" && recoveryAddress(address):
		a, found, err = l.accounts.AccountByMail(ctx, address)
	case address == "" && accountName.MatchString(name):
		a, found, err = l.env.Store.Account(ctx, name)
	default:
		return
	}
	if err != nil {
		l.env.Log.Warn("could not look up account recovery")
		return
	}
	if !found || !recoveryAddress(a.Mail) {
		return
	}
	subject, body := "EA Nation account name", fmt.Sprintf("Your EA Nation account name is %s.\r\n", a.Name)
	var hash string
	if name != "" {
		var secret [6]byte
		if _, err := rand.Read(secret[:]); err != nil {
			return
		}
		password := hex.EncodeToString(secret[:])
		encoded, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			return
		}
		hash = string(encoded)
		subject = "Rei Nation password recovery"
		body = fmt.Sprintf("Sign in as %s within 30 minutes using this recovery password: %s\r\n"+
			"After signing in, use Edit Account to choose a new password.\r\n", a.Name, password)
	}
	reserved, err := l.accounts.ReserveRecovery(ctx, a, hash)
	if err != nil {
		l.env.Log.Warn("could not reserve account recovery")
		return
	}
	if reserved {
		if err := l.env.SendRecoveryMail(ctx, a.Mail, subject, body); err != nil {
			l.env.Log.Warn("could not deliver account recovery email")
		}
	}
}

// useRecoveryPassword makes a mailed password the account's own, also in account.
func (l *lobby) useRecoveryPassword(ctx context.Context, account *storage.Account, password []byte) bool {
	if l.accounts == nil {
		return false
	}
	hash, err := l.accounts.RecoveryHash(ctx, account.ID)
	if err != nil || hash == "" || bcrypt.CompareHashAndPassword([]byte(hash), password) != nil {
		return false
	}
	used, err := l.accounts.UseRecovery(ctx, *account, hash)
	if err != nil || !used {
		return false
	}
	account.Hash = hash
	return true
}
