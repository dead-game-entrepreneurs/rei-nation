package nbastreetv3

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"time"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
)

// Both clients report a match with rank after they reconnect (0x2e73a0), so the
// record of who played outlives the lobby sockets and the game itself.
type startedMatch struct {
	id     int
	key    string // Tells the store which match a retried save is for.
	params string
	names  [2]string
	ids    [2]int64
	when   int64
	report string // The saved result, empty until one is. Guarded by resultMu.
	ended  bool   // Set once either player is back in the lobby.
}

// GAMEMODE values, named at 0x278b98. The fourth, Shoot Around, has no opponent.
const (
	worldChallenge = iota
	nbaChallenge
	exhibition
)

const (
	dunkContest   = 1 // GAMETYPE, named at 0x278c08.
	maxStat       = 1_000_000
	statSlots     = 16  // STAT is a 0x40-byte buffer (0x2e51f0).
	infoSlots     = 155 // INFO is a 0x26c-byte buffer (0x2e51cc).
	attributeSlot = 135 // ballerattr0 on the stats screen (0x27a47c).
	attributes    = 10
)

// These amounts are our own. online-map.md gives their basis under "Pausing" and "Rep and Street Points".
const (
	repKey, balanceKey = "rep", "balance"
	startingRep        = 100 // Above 0, because a win against 0 Rep gains nothing.
	minRep, maxRep     = 1, 9999
	maxRepChange       = 100
	winPoints          = 500
	lossPoints         = 100
	maxPauses          = 3
)

// recordKeys are the win, loss and disconnect stats of each GAMEMODE.
var recordKeys = [...]struct{ win, loss, disconnect string }{
	worldChallenge: {"wwin", "wloss", "wdisc"},
	nbaChallenge:   {"nwin", "nloss", "ndisc"},
	exhibition:     {"ewin", "eloss", "edisc"},
}

// recordSlots place the stats in STAT, in the order of the disc's NBASTREET3 list (0x2f2724).
var recordSlots = map[string]int{
	"games": 1, repKey: 2, "wwin": 3, "wloss": 4, "wdisc": 6, "forfeits": 7, "ewin": 9, "eloss": 10, "edisc": 11,
	"nwin": 12, "nloss": 13, "ndisc": 14, balanceKey: 15,
}

// playerStats are the stats screen rows. The best game goes in slot and the total in slot+1.
var playerStats = []struct {
	field, key string
	slot       int
}{
	{"STEALS", "steals", 2}, {"TRICKPT", "tricks", 4}, {"DUNK", "dunks", 7},
	{"BLOCK", "blocks", 11}, {"GAMEBRK", "gamebreakers", 13}, {"REBOUND", "boards", 19},
}

func bestKey(key string) string { return key + "_best" }

// rememberMatch is called with the lobby lock when a game starts.
func (l *lobby) rememberMatch(g *match) {
	if len(g.members) != 2 {
		return // The report names teams by player, so only one-on-one results are clear.
	}
	m := &startedMatch{id: g.id, key: rand.Text(), params: g.params, when: g.when}
	for i, member := range g.members {
		m.names[i], m.ids[i] = member.p.persona, member.p.personaID
		l.started[member.p.personaID] = m
	}
}

// quitFromMenu is the DISCn of a player who chose Quit, which both consoles report
// (0x2d6218). 1 is a lost connection.
const quitFromMenu = 2

type playerResult struct {
	score int
	left  int   // DISCn, 0 for a player who stayed.
	stats []int // In playerStats order, nil for a dunk contest.
}

type matchResult struct {
	mode     int
	contest  bool
	finished bool
	players  [2]playerResult // In startedMatch order.
}

type outcome int

const (
	undecided outcome = iota
	won
	lost
	forfeited
	disconnected
)

// outcome of player i. A quit is a loss, as the disc warns, and a win for the player who stayed.
func (r matchResult) outcome(i int) outcome {
	own, other := r.players[i], r.players[1-i]
	switch {
	case r.finished && own.score > other.score:
		return won
	case r.finished:
		return lost
	case own.left == quitFromMenu:
		return forfeited
	case other.left == quitFromMenu:
		return won
	case own.left != 0:
		return disconnected
	}
	return undecided
}

// repAfter is the disc's offline rule (0x2be3e0): a win gains 8 times the opponent's
// Rep over your own and a loss costs 4 times the reverse, rounded up and at most 100.
func repAfter(own, other int, o outcome) int {
	own, other = max(own, minRep), max(other, minRep)
	switch o {
	case won:
		return min(own+min((8*other+own-1)/own, maxRepChange), maxRep)
	case lost, forfeited:
		return max(own-min((4*own+other-1)/other, maxRepChange), minRep)
	}
	return own
}

// reportMatch answers rank. The client ignores the reply (0x33f078), but it comes after the
// save, so whatever either player opens next has the new totals.
func (l *lobby) reportMatch(ctx context.Context, p *player, f map[string]string) {
	defer p.client.Send(aries.Reply("rank", nil))
	l.logReport(p, f)
	l.resultMu.Lock() // Makes the second report wait until the first is saved.
	defer l.resultMu.Unlock()
	l.mu.Lock()
	var m *startedMatch
	if l.isOnline(p) {
		m = l.started[p.personaID]
	}
	if m == nil {
		l.mu.Unlock()
		l.ignoreReport(p, "no started match")
		return
	}
	result, ok := parseReport(m, f)
	summary := fmt.Sprint(result)
	when, err := time.Parse("2006.1.2 15:04:05", nameValue(f["WHEN"])) // The +ses time as text (0x4e2cb0).
	sameStart := err == nil && when.Unix() == m.when
	l.mu.Unlock()
	switch {
	case !ok:
		l.ignoreReport(p, "invalid fields")
	case !sameStart:
		l.ignoreReport(p, "another match")
	case m.report == summary:
		l.ignoreReport(p, "already saved")
	case m.report != "":
		l.ignoreReport(p, "differs from the saved report")
	case l.saveResult(ctx, m, result):
		m.report = summary // After a failure the other player's report can still save the match.
	}
}

func (l *lobby) ignoreReport(p *player, reason string) {
	p.client.Log().Info("result ignored", "reason", reason)
}

// logReport keeps the match settings and flags. Names and AUTH are never logged.
func (l *lobby) logReport(p *player, f map[string]string) {
	var args []any
	for _, key := range []string{"GAMEMODE", "GAMETYPE", "VENUE", "WINSCORE", "TEAM0SCR", "TEAM1SCR", "DISC0", "DISC1",
		"DISCTIME", "DISCUNPLUG", "DESYNC", "PADUNPLUG", "PADUNSTBL"} {
		args = append(args, strings.ToLower(key), numberOr(f[key], "none"))
	}
	p.client.Log().Info("result received", args...)
}

func parseReport(m *startedMatch, f map[string]string) (matchResult, bool) {
	var r matchResult
	r.mode = atoiDefault(f["GAMEMODE"], -1)
	if r.mode < 0 || r.mode >= len(recordKeys) {
		return r, false
	}
	r.contest = atoiDefault(f["GAMETYPE"], 0) == dunkContest
	var seen [2]bool
	for n := range r.players {
		suffix := strconv.Itoa(n)
		i := 0
		if name := personaValue(f["NAME"+suffix]); strings.EqualFold(name, m.names[1]) {
			i = 1
		} else if !strings.EqualFold(name, m.names[0]) {
			return r, false
		}
		score, ok := reportNumber(f["SCORE"+suffix])
		if !ok || seen[i] {
			return r, false
		}
		seen[i] = true
		r.players[i].score = score
		r.players[i].left = atoiDefault(f["DISC"+suffix], 0)
		if r.contest {
			continue // Its fields count other things than the stats screen shows.
		}
		for _, s := range playerStats {
			value, ok := reportNumber(f[s.field+suffix])
			if !ok {
				return r, false
			}
			r.players[i].stats = append(r.players[i].stats, value)
		}
	}
	a, b := r.players[0], r.players[1]
	if target := atoiDefault(f["WINSCORE"], 0); target > 0 {
		r.finished = max(a.score, b.score) >= target
	} else {
		r.finished = a.left == 0 && b.left == 0
	}
	r.finished = r.finished && a.score != b.score
	return r, true
}

func reportNumber(s string) (int, bool) {
	n, err := strconv.Atoi(s)
	return n, err == nil && n >= 0 && n <= maxStat
}

// saveResult adds one match to both players. Without a winner it counts only as
// played, and as a disconnect for whoever the report flags. It is called with resultMu.
func (l *lobby) saveResult(ctx context.Context, m *startedMatch, r matchResult) bool {
	if l.stats == nil {
		return false
	}
	totals, ok := l.storeResult(ctx, m, r)
	if !ok {
		return false
	}
	for i, id := range m.ids {
		l.setRecord(m.names[i], id, totals[i])
		l.announceRecord(m.names[i], id)
	}
	l.env.Log.Info("result saved", "mode", r.mode, "contest", r.contest, "finished", r.finished,
		"forfeit", r.outcome(0) == forfeited || r.outcome(1) == forfeited,
		"score", fmt.Sprintf("%d-%d", r.players[0].score, r.players[1].score))
	return true
}

// storeResult saves both players or neither, and returns their new totals.
func (l *lobby) storeResult(ctx context.Context, m *startedMatch, r matchResult) (totals [2]map[string]int, ok bool) {
	var saved [2]map[string]int // Both from before the match, because each Rep change needs the other's.
	for i, id := range m.ids {
		var err error
		if saved[i], err = l.numbers(ctx, id); err != nil {
			l.env.Log.Warn("could not load record", "error_type", fmt.Sprintf("%T", err))
			return totals, false
		}
	}
	changes := make([]storage.PersonaUpdates, len(m.ids))
	mode := r.mode
	if r.contest {
		mode = exhibition // The manual and guide call every contest "strictly for fun".
	}
	for i, player := range r.players {
		keys, o := recordKeys[mode], r.outcome(i)
		// The zeros put a player without a win on the rankings too.
		counts := map[string]int{"games": 1, keys.win: 0, keys.loss: 0, keys.disconnect: 0}
		switch o {
		case won:
			counts[keys.win] = 1
		case lost:
			counts[keys.loss] = 1
		case forfeited:
			counts[keys.loss], counts["forfeits"] = 1, 1
		case disconnected:
			counts[keys.disconnect] = 1
		}
		updates := matchUpdates(saved[i], counts, player.stats)
		if mode == worldChallenge {
			rep := repAfter(saved[i][repKey], saved[1-i][repKey], o)
			updates = append(updates, setNumber(repKey, rep),
				setNumber(balanceKey, saved[i][balanceKey]+points(o)))
		}
		changes[i] = storage.PersonaUpdates{Persona: m.ids[i], Updates: updates}
		totals[i] = updatedTotals(saved[i], updates)
	}
	err := l.stats.UpdateMatchStats(ctx, gameKey, m.key, changes)
	if errors.Is(err, storage.ErrMatchSaved) {
		// The first report's save worked, but its answer was lost.
		for i, id := range m.ids {
			if totals[i], err = l.numbers(ctx, id); err != nil {
				break
			}
		}
	}
	if err != nil {
		l.env.Log.Warn("could not save result", "error_type", fmt.Sprintf("%T", err))
		return totals, false
	}
	return totals, true
}

// updatedTotals are the saved numbers after updates, without another read that could fail.
func updatedTotals(saved map[string]int, updates []storage.StatUpdate) map[string]int {
	totals := maps.Clone(saved)
	for _, u := range updates {
		n := atoiDefault(u.Value, 0)
		if u.Add {
			n += totals[u.Key]
		}
		totals[u.Key] = n
	}
	return totals
}

// points are the Street Points a World Challenge pays.
func points(o outcome) int {
	switch o {
	case won:
		return winPoints
	case lost:
		return lossPoints
	}
	return 0
}

// setRecord keeps the new totals of a player in the lobby. It is called with resultMu, so
// older totals can't replace newer ones.
func (l *lobby) setRecord(name string, id int64, totals map[string]int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if p := l.online[strings.ToLower(name)]; p != nil && p.personaID == id {
		p.record = recordText(totals)
	}
}

// announceRecord sends a player's totals to everyone in the same court.
func (l *lobby) announceRecord(name string, id int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	p := l.online[strings.ToLower(name)]
	if p == nil || p.personaID != id || p.room == nil {
		return
	}
	for member := range p.room.members {
		member.client.Send(aries.Reply("+usr", l.playerInfo(p)))
	}
}

func matchUpdates(saved, counts map[string]int, stats []int) []storage.StatUpdate {
	var updates []storage.StatUpdate
	for key, n := range counts {
		updates = append(updates, storage.StatUpdate{Key: key, Value: strconv.Itoa(n), Add: true})
	}
	if stats != nil {
		for i, s := range playerStats {
			updates = append(updates, storage.StatUpdate{Key: s.key, Value: strconv.Itoa(stats[i]), Add: true},
				setNumber(bestKey(s.key), max(stats[i], saved[bestKey(s.key)])))
		}
	}
	return updates
}

func setNumber(key string, n int) storage.StatUpdate {
	return storage.StatUpdate{Key: key, Value: strconv.Itoa(n)}
}

// numbers reads every saved match stat of a persona. A saved Rep is never 0.
func (l *lobby) numbers(ctx context.Context, persona int64) (map[string]int, error) {
	if l.stats == nil {
		return nil, errNoStats
	}
	var keys []string
	for key := range recordSlots {
		keys = append(keys, key)
	}
	for _, s := range playerStats {
		keys = append(keys, s.key, bestKey(s.key))
	}
	_, values, err := l.stats.PersonaStats(ctx, gameKey, persona, keys)
	if err != nil {
		return nil, err
	}
	saved := make(map[string]int, len(values))
	for _, v := range values {
		saved[v.Key] = atoiDefault(wholeNumber(v.Value), 0)
	}
	if saved[repKey] == 0 {
		saved[repKey] = startingRep
	}
	return saved, nil
}

// statFields builds STAT and INFO. The stats screen reads the baller's attributes from INFO.
func (l *lobby) statFields(ctx context.Context, persona int64, baller string) (map[string]string, error) {
	saved, err := l.numbers(ctx, persona)
	if err != nil {
		return nil, err
	}
	var info [infoSlots]int
	for _, s := range playerStats {
		info[s.slot], info[s.slot+1] = saved[bestKey(s.key)], saved[s.key]
	}
	lines := aries.Frame{Body: baller}.Fields()
	for i := range attributes {
		info[attributeSlot+i] = max(atoiDefault(lines["ATTR"+strconv.Itoa(i)], 0), 0)
	}
	return map[string]string{"STAT": recordText(saved), "INFO": hexList(info[:])}, nil
}

func recordText(saved map[string]int) string {
	var stat [statSlots]int
	for key, slot := range recordSlots {
		stat[slot] = saved[key]
	}
	return hexList(stat[:])
}

// hexList is the client's "l*" text: comma-separated hex numbers (0x4e3a58).
func hexList(values []int) string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = strconv.FormatInt(int64(v), 16)
	}
	return strings.Join(out, ",")
}
