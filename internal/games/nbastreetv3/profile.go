package nbastreetv3

import (
	"context"
	"errors"
	"maps"
	"strings"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
)

const (
	// maxSettings is the buffer the usld callback copies the reply body into (0x4e4190).
	maxSettings = 1000
	// maxLines bounds each stored upload. A profile holds three of them (baller, court and
	// teams), and with the stats they must fit in one Aries frame of 64 KiB.
	maxLines = 20 * 1024
	// Persona text blobs live in the stats table under these keys.
	settingsKey = "settings"
	ballerKey   = "baller"
	courtKey    = "court"
	teamsKey    = "teams"
	trickKey    = "trickbook"
)

var errNoStats = errors.New("stats store unavailable")

type personaFinder interface {
	PersonaByName(context.Context, string) (storage.Persona, bool, error)
}

// ballerFields are the cbal lines kept verbatim. The reply parser (0x2e4ba0)
// reads BVER, RECIPE, BDATA and BLOCK, so they go back exactly as sent.
var ballerFields = map[string]bool{
	"BVER": true, "RECIPE": true, "BDATA": true, "BLOCK": true, "COST": true, "BNEW": true,
	"ATTR0": true, "ATTR1": true, "ATTR2": true, "ATTR3": true, "ATTR4": true,
	"ATTR5": true, "ATTR6": true, "ATTR7": true, "ATTR8": true, "ATTR9": true,
}

// courtFields are the ccrt lines. The profile parser reads COURT, CVER and CLOCK (0x2e4e60).
var courtFields = map[string]bool{"COURT": true, "CVER": true, "CLOCK": true, "COST": true}

// keepLines returns the body lines whose keys are in fields, unchanged.
func keepLines(body string, fields map[string]bool) string {
	var kept []string
	for line := range strings.SplitSeq(body, "\n") {
		key, _, ok := strings.Cut(line, "=")
		if ok && fields[strings.ToUpper(key)] {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}

// profileReply is the stats and the stored baller, court and teams, as gpro and cbal return them.
func (l *lobby) profileReply(ctx context.Context, tag string, persona int64, fields map[string]string) (aries.Frame, error) {
	var lines []string
	var baller string
	for _, key := range []string{ballerKey, courtKey, teamsKey} {
		text, err := l.personaText(ctx, persona, key)
		if err != nil {
			return aries.Frame{}, err
		}
		if key == ballerKey {
			baller = text
		}
		if text != "" {
			lines = append(lines, text)
		}
	}
	stats, err := l.statFields(ctx, persona, baller)
	if err != nil {
		return aries.Frame{}, err
	}
	maps.Copy(stats, fields)
	return withLines(aries.Reply(tag, stats), strings.Join(lines, "\n")), nil
}

func (l *lobby) personaText(ctx context.Context, persona int64, key string) (string, error) {
	if l.stats == nil {
		return "", errNoStats
	}
	_, values, err := l.stats.PersonaStats(ctx, gameKey, persona, []string{key})
	if err != nil || len(values) == 0 {
		return "", err
	}
	return values[0].Text, nil
}

func (l *lobby) setPersonaText(ctx context.Context, persona int64, key, text string) error {
	if l.stats == nil {
		return errNoStats
	}
	return l.stats.UpdateStats(ctx, gameKey, persona, []storage.StatUpdate{{Key: key, Value: "0", Text: &text}})
}

// profile answers gpro. The lobby-entry handler (0x2e5380) reads STAT, the
// baller lines and TEAMS, and asks for a new baller when none come back.
func (l *lobby) profile(ctx context.Context, p *player, field string) {
	name := personaValue(field)
	l.mu.Lock()
	if name == "" {
		name = p.persona
	}
	var id int64
	if found := l.online[strings.ToLower(name)]; found != nil {
		name, id = found.persona, found.personaID
	}
	l.mu.Unlock()
	if id == 0 {
		finder, ok := l.env.Store.(personaFinder)
		if !ok {
			p.client.Send(aries.Reply("gproimst", nil))
			return
		}
		persona, ok, err := finder.PersonaByName(ctx, name)
		if err != nil {
			l.storeFailure(p.client, "gpro", err)
			return
		}
		if !ok {
			p.client.Send(aries.Reply("gproimst", nil))
			return
		}
		name, id = persona.Name, persona.ID
	}
	reply, err := l.profileReply(ctx, "gpro", id, map[string]string{"PERS": name})
	if err != nil {
		l.storeFailure(p.client, "gpro", err)
		return
	}
	p.client.Send(reply)
}

// createBaller stores the cbal lines for the selected persona and echoes them,
// as the cbal handler (0x2e68d0) parses the same profile body as gpro.
func (l *lobby) createBaller(ctx context.Context, p *player, body string) {
	l.mu.Lock()
	name, id := p.persona, p.personaID
	l.mu.Unlock()
	baller := keepLines(body, ballerFields)
	if id == 0 || len(baller) > maxLines || strings.ContainsRune(baller, 0) || !strings.Contains(baller, "BVER=") {
		p.client.Send(aries.Reply("cbalfail", nil))
		return
	}
	if err := l.savePurchase(ctx, name, id, ballerKey, baller); err != nil {
		l.storeFailure(p.client, "cbal", err)
		return
	}
	reply, err := l.profileReply(ctx, "cbal", id, nil)
	if err != nil {
		l.storeFailure(p.client, "cbal", err)
		return
	}
	p.client.Send(reply)
	l.announceRecord(name, id)
}

// savePurchase stores a baller or court together with the Street Points it cost.
// COST is what the player spent since the last upload (0x2e6850, 0x2e7000).
func (l *lobby) savePurchase(ctx context.Context, name string, persona int64, key, lines string) error {
	l.resultMu.Lock()
	defer l.resultMu.Unlock()
	saved, err := l.numbers(ctx, persona)
	if err != nil {
		return err
	}
	updates := []storage.StatUpdate{{Key: key, Value: "0", Text: &lines}}
	f := aries.Frame{Body: lines}.Fields()
	if key == ballerKey && f["BNEW"] == "1" {
		// "You will lose all Reputation, Points and Clothing", as the disc warns.
		// Without a change nothing is written, so a player without a match stays off the lists.
		if saved[repKey] != startingRep {
			updates = append(updates, setNumber(repKey, startingRep))
		}
		if saved[balanceKey] != 0 {
			updates = append(updates, setNumber(balanceKey, 0))
		}
	} else if cost := atoiDefault(f["COST"], 0); cost > 0 {
		updates = append(updates, setNumber(balanceKey, max(saved[balanceKey]-cost, 0)))
	}
	if err := l.stats.UpdateStats(ctx, gameKey, persona, updates); err != nil {
		return err
	}
	l.setRecord(name, persona, updatedTotals(saved, updates))
	return nil
}

// saveLines stores an upload whose handler reads only the reply status: ccrt (0x2e7078),
// ctms (0x2e6c90) and ctbk (0x2e5720). Without a reply the client reports a connection error.
func (l *lobby) saveLines(ctx context.Context, p *player, tag, key, required string, fields map[string]bool, body string) {
	l.mu.Lock()
	name, id := p.persona, p.personaID
	l.mu.Unlock()
	lines := keepLines(body, fields)
	if id == 0 || len(lines) > maxLines || strings.ContainsRune(lines, 0) || !strings.Contains(lines, required+"=") {
		p.client.Send(aries.Reply(tag+"fail", nil))
		return
	}
	var err error
	if key == courtKey {
		err = l.savePurchase(ctx, name, id, key, lines)
	} else {
		err = l.setPersonaText(ctx, id, key, lines)
	}
	if err != nil {
		l.storeFailure(p.client, tag, err)
		return
	}
	p.client.Send(aries.Reply(tag, nil))
	if key == courtKey {
		l.announceRecord(name, id)
	}
}

// loadCourt answers gcrt with the court lines of the named player (0x2e55e0).
func (l *lobby) loadCourt(ctx context.Context, p *player, name string) {
	l.mu.Lock()
	signedIn := l.isOnline(p)
	id := p.personaID
	if owner := l.online[strings.ToLower(personaValue(name))]; owner != nil {
		id = owner.personaID
	} else if name != "" {
		id = 0
	}
	l.mu.Unlock()
	if !signedIn || id == 0 {
		p.client.Send(aries.Reply("gcrtimst", nil))
		return
	}
	court, err := l.personaText(ctx, id, courtKey)
	if err != nil {
		l.storeFailure(p.client, "gcrt", err)
		return
	}
	if court == "" {
		p.client.Send(aries.Reply("gcrtimst", nil))
		return
	}
	p.client.Send(withLines(aries.Reply("gcrt", nil), court))
}

// loadBaller answers gbal with the stored baller lines.
func (l *lobby) loadBaller(ctx context.Context, p *player) {
	l.mu.Lock()
	id := p.personaID
	l.mu.Unlock()
	if id == 0 {
		p.client.Send(aries.Reply("gbalimst", nil))
		return
	}
	baller, err := l.personaText(ctx, id, ballerKey)
	if err != nil {
		l.storeFailure(p.client, "gbal", err)
		return
	}
	if baller == "" {
		p.client.Send(aries.Reply("gbalimst", nil))
		return
	}
	p.client.Send(withLines(aries.Reply("gbal", nil), baller))
}

// loadSettings answers usld with the body the persona last saved with ussv.
// The client stores the raw body, so an empty one means no saved settings.
func (l *lobby) loadSettings(ctx context.Context, p *player) {
	l.mu.Lock()
	id := p.personaID
	l.mu.Unlock()
	var body string
	if id != 0 {
		var err error
		if body, err = l.personaText(ctx, id, settingsKey); err != nil {
			l.storeFailure(p.client, "usld", err)
			return
		}
	}
	reply := aries.Reply("usld", nil)
	reply.Body = body
	p.client.Send(reply)
}

func (l *lobby) saveSettings(ctx context.Context, p *player, body string) {
	l.mu.Lock()
	id := p.personaID
	l.mu.Unlock()
	if id == 0 || len(body) > maxSettings || strings.ContainsRune(body, 0) {
		p.client.Send(aries.Reply("ussvfail", nil))
		return
	}
	if err := l.setPersonaText(ctx, id, settingsKey, body); err != nil {
		l.storeFailure(p.client, "ussv", err)
		return
	}
	p.client.Send(aries.Reply("ussv", nil))
}

func withLines(f aries.Frame, lines string) aries.Frame {
	if lines != "" {
		if f.Body != "" {
			f.Body += "\n"
		}
		f.Body += lines
	}
	return f
}
