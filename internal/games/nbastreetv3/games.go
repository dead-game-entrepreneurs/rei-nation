package nbastreetv3

import (
	"crypto/rand"
	"encoding/binary"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
)

// Games follow the record LobbyApi parses at 0x4da048: IDENT, NAME, HOST, PARAMS,
// flags, sizes, SEED, WHEN and per-player OPIDn, OPPOn, ADDRn, LADDRn, OPPARAMn, OPFLAGn.
const (
	maxGames    = 200
	maxGameSize = 8
	maxParams   = 255 // PARAMS is a 0x104-byte buffer.
	maxOpParams = 35  // OPPARAMn and PARTPARAMSn are 0x24-byte buffers.
)

type gameMember struct {
	p      *player
	params string
	flags  string
}

type match struct {
	id                  int
	name, pass          string
	params, partParams  string
	custFlags, sysFlags string
	priv, room          string
	minSize, maxSize    int
	members             []gameMember // The host is always first.
	seed                uint32
	when                int64
	started             bool
	court               *room          // Set when the court has a password.
	invited             map[int64]bool // Personas from outside it that a player here messaged.
}

// openTo reports whether p may see and join the game. A challenge from Messenger reaches
// friends outside the court, so a private message from a player in the game lets them in.
func (g *match) openTo(p *player) bool {
	return g.court == nil || g.court == p.room || g.court.owner == p.personaID || g.index(p) >= 0 || g.invited[p.personaID]
}

func (g *match) host() *player { return g.members[0].p }

func (g *match) index(p *player) int {
	for i, m := range g.members {
		if m.p == p {
			return i
		}
	}
	return -1
}

// record is the game as the viewer sees it. A nil viewer omits SELF, as in a search.
func (g *match) record(viewer *player) map[string]string {
	f := map[string]string{
		"IDENT": strconv.Itoa(g.id), "NAME": g.name, "HOST": g.host().persona, "PARAMS": g.params,
		"ROOM": g.room, "CUSTFLAGS": g.custFlags, "SYSFLAGS": g.sysFlags, "COUNT": strconv.Itoa(len(g.members)),
		"PRIV": g.priv, "MINSIZE": strconv.Itoa(g.minSize), "MAXSIZE": strconv.Itoa(g.maxSize),
		"NUMPART": "1", "PARTSIZE0": strconv.Itoa(g.maxSize), "PARTPARAMS0": g.partParams,
		"SEED": strconv.FormatUint(uint64(g.seed), 10), "WHEN": strconv.FormatInt(g.when, 10),
	}
	if viewer != nil {
		f["SELF"] = viewer.persona
	}
	for i, m := range g.members {
		n := strconv.Itoa(i)
		f["OPID"+n] = strconv.FormatInt(m.p.personaID, 10)
		f["OPPO"+n] = m.p.persona
		f["ADDR"+n] = m.p.client.Addr().String()
		f["LADDR"+n] = m.p.localAddr()
		f["MADDR"+n] = ""
		f["OPPART"+n] = "0"
		f["OPPARAM"+n] = m.params
		f["OPFLAG"+n] = m.flags
	}
	return f
}

func atoiDefault(s string, def int) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return def
}

// searchGames answers gsea with a count and one +gam per open game (0x2e0630).
func (l *lobby) searchGames(p *player, f map[string]string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	games := l.gamesFor(p)
	start := max(atoiDefault(f["START"], 0), 0)
	count := min(max(atoiDefault(f["COUNT"], 50), 0), 100)
	if start > len(games) {
		start = len(games)
	}
	games = games[start:min(start+count, len(games))]
	p.client.Send(aries.Reply("gsea", map[string]string{"COUNT": strconv.Itoa(len(games))}))
	for _, g := range games {
		p.client.Send(aries.Reply("+gam", g.record(nil)))
	}
}

func (l *lobby) openGames() []*match {
	games := make([]*match, 0, len(l.games))
	for _, g := range l.games {
		if !g.started {
			games = append(games, g)
		}
	}
	sort.Slice(games, func(i, j int) bool { return games[i].id < games[j].id })
	return games
}

// gamesFor is openGames without the games p may not join.
func (l *lobby) gamesFor(p *player) []*match {
	return slices.DeleteFunc(l.openGames(), func(g *match) bool { return !g.openTo(p) })
}

// announceGame updates the search results with +gam and the game's own room with +agm.
// A record without NAME removes the game (0x4d9920, 0x4d9b00).
func (l *lobby) announceGame(g *match) {
	info := g.record(nil)
	removed := g.started || l.games[g.id] == nil
	if removed {
		info = map[string]string{"IDENT": strconv.Itoa(g.id)}
	}
	for _, p := range l.online {
		if removed || g.openTo(p) {
			p.client.Send(aries.Reply("+gam", info))
		}
	}
	if r := l.rooms[atoiDefault(g.room, 0)]; r != nil {
		for member := range r.members {
			member.client.Send(aries.Reply("+agm", info))
		}
	}
}

// listRoomGames fills View Challenges, which reads only +agm (0x2776d4).
// The client empties that list when it changes rooms (0x4d6b98).
func (l *lobby) listRoomGames(p *player) {
	if p.room == nil {
		return
	}
	for _, g := range l.openGames() {
		if g.room == strconv.Itoa(p.room.id) {
			p.client.Send(aries.Reply("+agm", g.record(nil)))
		}
	}
}

func (l *lobby) updateMembers(g *match, except *player) {
	for _, m := range g.members {
		if m.p != except {
			m.p.client.Send(aries.Reply("+mgm", g.record(m.p)))
		}
	}
}

// gameRoom is the room a game is listed under. The challenge lists skip games
// whose ROOM is 0 (0x2e1290). Nobody can list a game in a court that would refuse them.
func (l *lobby) gameRoom(p *player, requested string) string {
	if r := l.rooms[atoiDefault(requested, 0)]; r != nil && r.admits(p, "") {
		return strconv.Itoa(r.id)
	}
	if p.room != nil {
		return strconv.Itoa(p.room.id)
	}
	return "0"
}

func (l *lobby) createGame(p *player, f map[string]string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.isOnline(p) {
		p.client.Send(aries.Reply("gcremaut", nil))
		return
	}
	name := nameValue(f["NAME"])
	// Sizes, flags and lengths only: NAME and PARAMS hold persona names.
	p.client.Log().Info("game requested", "room", numberOr(f["ROOM"], "none"),
		"min", numberOr(f["MINSIZE"], "none"), "max", numberOr(f["MAXSIZE"], "none"), "custflags", numberOr(f["CUSTFLAGS"], "none"),
		"sysflags", numberOr(f["SYSFLAGS"], "none"), "name_len", len(name), "params_len", len(f["PARAMS"]), "params_numbers", paramNumbers(f["PARAMS"]))
	g := &match{
		name: name, pass: nameValue(f["PASS"]), params: f["PARAMS"], partParams: f["PARTPARAMS0"],
		custFlags: numberOr(f["CUSTFLAGS"], "0"), sysFlags: numberOr(f["SYSFLAGS"], "0"), priv: numberOr(f["PRIV"], "0"),
		minSize: atoiDefault(f["MINSIZE"], 2), maxSize: atoiDefault(f["MAXSIZE"], 2),
		room: l.gameRoom(p, f["ROOM"]),
	}
	if name == "" || !wireText(name, 35) || !wireText(g.pass, 32) || !wireText(g.params, maxParams) ||
		!wireText(g.partParams, maxOpParams) || g.maxSize < 1 || g.maxSize > maxGameSize ||
		g.minSize < 1 || g.minSize > g.maxSize || len(l.games) >= maxGames {
		p.client.Send(aries.Reply("gcreiprm", nil))
		return
	}
	for _, other := range l.games {
		if strings.EqualFold(other.name, name) && other.index(p) < 0 {
			p.client.Send(aries.Reply("gcredupl", nil))
			return
		}
	}
	if r := l.rooms[atoiDefault(g.room, 0)]; r != nil && r.pass != "" {
		g.court, g.invited = r, make(map[int64]bool)
	}
	l.leaveGame(p)
	var random [4]byte
	rand.Read(random[:])
	g.seed = binary.BigEndian.Uint32(random[:])%2147483647 + 1
	g.when = time.Now().Unix()
	g.id = l.nextGame
	l.nextGame++
	g.members = []gameMember{memberFrom(p, f)}
	l.games[g.id] = g
	p.game = g
	p.client.Send(aries.Reply("gcre", g.record(p)))
	// gcre and gjoi set waitingForFirstGamePacket, which only a +mgm with NAME
	// clears (0x2db814). Without it the host stays on LOADING until it gives up.
	l.updateMembers(g, nil)
	l.announceGame(g)
}

// paramNumbers is PARAMS without its six leading persona names, for the log.
func paramNumbers(params string) string {
	parts := strings.SplitN(params, ",", 7)
	if len(parts) < 7 {
		return ""
	}
	return printable(parts[6])
}

func memberFrom(p *player, f map[string]string) gameMember {
	params := f["USERPARAMS"]
	if !wireText(params, maxOpParams) {
		params = ""
	}
	return gameMember{p: p, params: params, flags: numberOr(f["USERFLAGS"], "0")}
}

func numberOr(s, def string) string {
	if _, err := strconv.ParseInt(s, 0, 64); err == nil {
		return s
	}
	return def
}

func (l *lobby) findGame(f map[string]string) *match {
	if id, err := strconv.Atoi(f["IDENT"]); err == nil {
		return l.games[id]
	}
	name := nameValue(f["NAME"])
	for _, g := range l.games {
		if name != "" && strings.EqualFold(g.name, name) {
			return g
		}
	}
	return nil
}

func (l *lobby) joinGame(p *player, f map[string]string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.isOnline(p) {
		p.client.Send(aries.Reply("gjoimaut", nil))
		return
	}
	g := l.findGame(f)
	switch {
	case g == nil:
		p.client.Send(aries.Reply("gjoiugam", nil))
	case g.index(p) >= 0:
		p.client.Send(aries.Reply("gjoi", g.record(p)))
		p.client.Send(aries.Reply("+mgm", g.record(p)))
	case g.started:
		p.client.Send(aries.Reply("gjoiprog", nil))
	case g.pass != "" && g.pass != nameValue(f["PASS"]), !g.openTo(p):
		p.client.Send(aries.Reply("gjoipass", nil))
	case len(g.members) >= g.maxSize:
		p.client.Send(aries.Reply("gjoifull", nil))
	default:
		l.addMember(p, g, f, "gjoi")
	}
}

func (l *lobby) addMember(p *player, g *match, f map[string]string, tag string) {
	l.leaveGame(p)
	g.members = append(g.members, memberFrom(p, f))
	p.game = g
	p.client.Send(aries.Reply(tag, g.record(p)))
	l.updateMembers(g, nil)
	l.announceGame(g)
}

// gameKind returns GAMETYPE and GAMEMODE from PARAMS, where blank numbers are 0 (0x2e2070).
func gameKind(params string) (gameType, mode int) {
	parts := strings.Split(strings.TrimSpace(params), ",")
	at := func(i int) int {
		if i >= len(parts) {
			return 0
		}
		return atoiDefault(parts[i], 0)
	}
	return at(18), at(19)
}

// quickGame answers gqwk with the oldest open public game of the wanted kind. Best Match
// names it (0x2e3e70). Play Now is for NBA Challenges and names nothing (0x2e3dc8).
func (l *lobby) quickGame(p *player, f map[string]string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.isOnline(p) {
		p.client.Send(aries.Reply("gqwkmaut", nil))
		return
	}
	wantType, wantMode := 0, nbaChallenge
	if f["OPTIMATCH"] == "1" {
		wantType, wantMode = atoiDefault(f["GAMETYPE"], 0), atoiDefault(f["GAMEMODE"], 0)
	}
	for _, g := range l.gamesFor(p) {
		if gameType, mode := gameKind(g.params); gameType != wantType || mode != wantMode {
			continue
		}
		if g.pass == "" && g.priv == "0" && len(g.members) < g.maxSize && g.index(p) < 0 {
			l.addMember(p, g, f, "gqwk")
			return
		}
	}
	p.client.Send(aries.Reply("gqwkugam", nil))
}

func (l *lobby) leaveGameCommand(p *player, tag string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	g := p.game
	if g == nil {
		p.client.Send(aries.Reply(tag+"ugam", nil))
		return
	}
	if tag == "gdel" && g.host() != p {
		p.client.Send(aries.Reply("gdelauth", nil))
		return
	}
	ident := strconv.Itoa(g.id)
	l.leaveGame(p)
	p.client.Send(aries.Reply(tag, map[string]string{"IDENT": ident}))
}

// leaveGame removes p from its game. A game whose host leaves is closed for everyone.
func (l *lobby) leaveGame(p *player) {
	g := p.game
	if g == nil {
		return
	}
	p.game = nil
	i := g.index(p)
	if i < 0 {
		return
	}
	if i > 0 && !g.started {
		g.members = append(g.members[:i], g.members[i+1:]...)
		l.updateMembers(g, nil)
		l.announceGame(g)
		return
	}
	delete(l.games, g.id)
	closed := aries.Reply("+mgm", map[string]string{"IDENT": strconv.Itoa(g.id)})
	for _, m := range g.members {
		if m.p != p {
			m.p.game = nil
			m.p.client.Send(closed)
		}
	}
	if !g.started {
		l.announceGame(g) // A started game already left the lists.
	}
}

// dropFromGame handles a closed socket. Clients close theirs to enter a started match,
// so the others hear nothing: an empty +mgm would cancel the match for them.
func (l *lobby) dropFromGame(p *player) {
	g := p.game
	if g == nil || !g.started {
		l.leaveGame(p)
		return
	}
	p.game = nil
	if i := g.index(p); i >= 0 {
		g.members = append(g.members[:i], g.members[i+1:]...)
	}
	if len(g.members) == 0 {
		delete(l.games, g.id)
	}
}

// setGame answers gset. The host changes the parameters. A joiner sends only its
// own USERFLAGS or USERPARAMS (0x2e2d10), and the host hears of it if they changed.
func (l *lobby) setGame(p *player, f map[string]string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	g := p.game
	if g == nil || g.index(p) < 0 {
		p.client.Send(aries.Reply("gsetugam", nil))
		return
	}
	me := &g.members[g.index(p)]
	before := *me
	if v, ok := f["USERPARAMS"]; ok && wireText(v, maxOpParams) {
		me.params = v
	}
	if v, ok := f["USERFLAGS"]; ok {
		me.flags = numberOr(v, me.flags)
	}
	if g.host() != p {
		p.client.Send(aries.Reply("gset", g.record(p)))
		if *me != before {
			l.updateMembers(g, p)
		}
		return
	}
	if v, ok := f["PARAMS"]; ok && wireText(v, maxParams) {
		g.params = v
	}
	if v, ok := f["CUSTFLAGS"]; ok {
		g.custFlags = numberOr(v, g.custFlags)
	}
	if v, ok := f["SYSFLAGS"]; ok {
		g.sysFlags = numberOr(v, g.sysFlags)
	}
	p.client.Send(aries.Reply("gset", g.record(p)))
	l.updateMembers(g, p)
	l.announceGame(g)
}

// startGame answers gsta from the host and sends +ses to every member.
// The client raises its play event from +ses (0x4d86e8).
func (l *lobby) startGame(p *player) {
	l.mu.Lock()
	defer l.mu.Unlock()
	g := p.game
	if g == nil || g.host() != p {
		p.client.Send(aries.Reply("gstaugam", nil))
		return
	}
	if g.started {
		// A second start would let the same match be reported twice.
		p.client.Send(aries.Reply("gsta", map[string]string{"IDENT": strconv.Itoa(g.id)}))
		return
	}
	if len(g.members) < g.minSize {
		p.client.Send(aries.Reply("gstasize", nil))
		return
	}
	if l.peers != nil {
		peers := make([]peer, len(g.members))
		for i, m := range g.members {
			peers[i] = peer{m.p.persona, m.p.client.Addr()}
		}
		if !l.peers.admit(peers...) {
			p.client.Log().Warn("game not started", "gid", g.id, "reason", "refused by the relay")
			p.client.Send(aries.Reply("gstafull", nil))
			return
		}
	}
	g.started = true
	g.when = time.Now().Unix()
	l.rememberMatch(g)
	// The list update goes first: after +ses the clients tear the lobby down to load the match.
	l.announceGame(g)
	p.client.Send(aries.Reply("gsta", map[string]string{"IDENT": strconv.Itoa(g.id)}))
	for _, m := range g.members {
		m.p.client.Send(aries.Reply("+ses", g.record(m.p)))
	}
	p.client.Log().Info("game started", "gid", g.id, "players", len(g.members))
}
