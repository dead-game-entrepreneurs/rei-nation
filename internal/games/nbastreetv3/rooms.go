package nbastreetv3

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
)

// Rooms are named City.Court and described by a court number, which the client
// turns into the court's name (0x2e0240). Numbers follow the disc's CourtNN files.
var defaultRooms = []struct{ name, court string }{
	{"General.General", "21"}, // The shared room, which the court lists hide (0x2e0db8).
	{"Permanent Courts.Court00", "0"}, {"Permanent Courts.Court01", "1"},
	{"Permanent Courts.Court03", "3"}, {"Permanent Courts.Court04", "4"},
	{"Permanent Courts.Court05", "5"}, {"Permanent Courts.Court06", "6"},
	{"Permanent Courts.Court09", "9"}, {"Permanent Courts.Court10", "10"},
	// The disc allows dunk contests only on these three courts (0x2e0398).
	{"Permanent Courts.Court29", "29"}, {"Permanent Courts.Court41", "41"}, {"Permanent Courts.Court49", "49"},
}

const (
	roomLimit    = 50
	maxUserRooms = 50
	maxRoomDesc  = 131 // D is a 0x84-byte buffer (0x4d89f0).
	maxRoomPass  = 32
)

type room struct {
	id        int
	name      string
	desc      string // The court number. 25 is a player-made court (0x2df9e8).
	pass      string // Empty lets anyone in.
	permanent bool
	owner     int64 // The persona that made the court.
	members   map[*player]bool
}

func newRooms() (map[int]*room, int) {
	rooms := make(map[int]*room)
	for i, r := range defaultRooms {
		rooms[i+1] = &room{id: i + 1, name: r.name, desc: r.court, permanent: true, members: make(map[*player]bool)}
	}
	return rooms, len(defaultRooms) + 1
}

// flags sets bit 16 on a court with a password. The court browser asks for one when
// it is set (0x4d8aa0, 0x2e00e0).
func (r *room) flags() string {
	if r.pass != "" {
		return "AP"
	}
	return "A"
}

// admits reports whether p may enter with this password. The disc sends none when a
// player returns to their own court.
func (r *room) admits(p *player, pass string) bool {
	return r.pass == "" || p.room == r || r.owner == p.personaID || r.pass == pass
}

func roomInfo(r *room) aries.Frame {
	return aries.Reply("+rom", map[string]string{
		"I": strconv.Itoa(r.id), "N": r.name, "DN": r.name, "D": r.desc, "F": r.flags(),
		"T": strconv.Itoa(len(r.members)), "L": strconv.Itoa(roomLimit),
	})
}

// listRooms sends rooms sorted by name, as the browser walks rows with one prefix.
func (l *lobby) listRooms(p *player) {
	rooms := make([]*room, 0, len(l.rooms))
	for _, r := range l.rooms {
		rooms = append(rooms, r)
	}
	sort.Slice(rooms, func(i, j int) bool { return rooms[i].name < rooms[j].name })
	for _, r := range rooms {
		p.client.Send(roomInfo(r))
	}
}

func (l *lobby) broadcast(f aries.Frame) {
	for _, p := range l.online {
		p.client.Send(f)
	}
}

func (l *lobby) findRoom(f map[string]string) *room {
	if id, err := strconv.Atoi(f["IDENT"]); err == nil {
		return l.rooms[id]
	}
	name := nameValue(f["NAME"])
	for _, r := range l.rooms {
		if strings.EqualFold(r.name, name) {
			return r
		}
	}
	return nil
}

// move joins a room by IDENT or NAME. IDENT=0 leaves the current room.
// The reply handler (0x2decf0) reads NAME.
func (l *lobby) move(p *player, f map[string]string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.isOnline(p) {
		p.client.Send(aries.Reply("movemaut", nil))
		return
	}
	if f["IDENT"] == "0" || f["IDENT"] == "" && nameValue(f["NAME"]) == "" {
		l.leaveRoom(p)
		p.client.Send(aries.Reply("move", map[string]string{"IDENT": "0", "NAME": "", "COUNT": "0"}))
		return
	}
	r := l.findRoom(f)
	switch {
	case r == nil:
		p.client.Send(aries.Reply("moveurom", nil))
	case len(r.members) >= roomLimit && p.room != r:
		p.client.Send(aries.Reply("movefull", nil))
	case !r.admits(p, nameValue(f["PASS"])):
		p.client.Send(aries.Reply("movepass", nil)) // Shown as "Invalid Password." (0x27e0d8).
		p.client.Log().Info("room refused", "room", r.id, "reason", "password")
	default:
		l.joinRoom(p, r, "move")
		p.client.Log().Info("room entered", "room", r.id, "court", numberOr(r.desc, "none"))
	}
}

// createRoom answers room, which makes a player room named @City.Persona and joins it.
func (l *lobby) createRoom(p *player, f map[string]string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	name := nameValue(f["NAME"])
	if !l.isOnline(p) {
		p.client.Send(aries.Reply("roommaut", nil))
		return
	}
	if name == "" || !wireText(name, 32) || l.findRoom(map[string]string{"NAME": name}) != nil ||
		len(l.rooms) >= len(defaultRooms)+maxUserRooms {
		p.client.Send(aries.Reply("roomdupl", nil))
		return
	}
	pass := nameValue(f["PASS"])
	if !wireText(pass, maxRoomPass) {
		p.client.Send(aries.Reply("roompass", nil))
		return
	}
	desc := nameValue(f["DESC"])
	if !wireText(desc, maxRoomDesc) {
		desc = ""
	}
	r := &room{id: l.nextRoom, name: name, desc: desc, pass: pass, owner: p.personaID, members: make(map[*player]bool)}
	l.nextRoom++
	l.rooms[r.id] = r
	l.joinRoom(p, r, "room")
}

func (l *lobby) joinRoom(p *player, r *room, tag string) {
	if p.room != r {
		l.leaveRoom(p)
		p.room = r
		r.members[p] = true
	}
	p.client.Send(aries.Reply(tag, map[string]string{
		"IDENT": strconv.Itoa(r.id), "NAME": r.name, "COUNT": strconv.Itoa(len(r.members)),
		"FLAGS": r.flags(), "LIMIT": strconv.Itoa(roomLimit), "DESC": r.desc,
	}))
	l.listRoomGames(p)
	l.broadcast(roomInfo(r))
	for member := range r.members {
		member.client.Send(aries.Reply("+who", l.playerInfo(member)))
		// The list includes the member itself, so a player alone still counts as one user.
		for other := range r.members {
			member.client.Send(aries.Reply("+usr", l.playerInfo(other)))
		}
	}
}

// kick answers PERS from a court's creator. The empty +who clears the removed player's
// court, and the disc then shows "You have been booted from the room" (0x2db888).
func (l *lobby) kick(p *player, f map[string]string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	target := l.online[strings.ToLower(personaValue(f["PERS"]))]
	switch {
	case !l.isOnline(p):
		p.client.Send(aries.Reply("kickmaut", nil))
	case p.room == nil || p.room.owner != p.personaID || target == p:
		p.client.Send(aries.Reply("kickauth", nil))
	case target == nil || target.room != p.room:
		p.client.Send(aries.Reply("kickuusr", nil))
	default:
		p.client.Send(aries.Reply("kick", nil))
		if target.game != nil && !target.game.started {
			l.leaveGame(target)
		}
		l.leaveRoom(target)
		target.client.Send(aries.Reply("+who", l.playerInfo(target)))
		p.client.Log().Info("player removed from room", "room", p.room.id, "persona", target.persona)
	}
}

func (l *lobby) leaveRoom(p *player) {
	r := p.room
	if r == nil {
		return
	}
	p.room = nil
	delete(r.members, p)
	departure := aries.Reply("+usr", map[string]string{"I": strconv.FormatInt(p.personaID, 10)})
	for member := range r.members {
		member.client.Send(departure)
	}
	if !r.permanent && len(r.members) == 0 {
		delete(l.rooms, r.id)
		l.broadcast(aries.Reply("+rom", map[string]string{"I": strconv.Itoa(r.id)}))
		return
	}
	l.broadcast(roomInfo(r))
}

// playerInfo follows the record parsed at 0x4da578, where R is the room number, not its name.
// The court's player card reads wins and losses from S (0x2e16a8), a 0x84-byte buffer.
func (l *lobby) playerInfo(p *player) map[string]string {
	roomID, roomName, roomCount, roomFlags := "0", "", "0", "A"
	if p.room != nil {
		roomID, roomName, roomCount, roomFlags = strconv.Itoa(p.room.id), p.room.name, strconv.Itoa(len(p.room.members)), p.room.flags()
	}
	remote := p.client.Addr().String()
	return map[string]string{
		"I": strconv.FormatInt(p.personaID, 10), "M": p.account.Name, "N": p.persona, "F": "", "P": "80",
		"S": p.record, "X": "", "G": "0", "AT": "", "CL": "511", "LV": "1049601", "MD": "0", "R": roomID,
		"US": "", "HW": "0", "RP": "0", "LO": p.account.Loc, "CI": "0", "CT": "0",
		"A": remote, "LA": p.localAddr(), "RI": roomID, "RT": roomCount, "RM": roomName, "RF": roomFlags,
	}
}

// lookupUser answers user PERS=..., which the menus send when viewing a player.
func (l *lobby) lookupUser(ctx context.Context, p *player, f map[string]string) {
	name := personaValue(f["PERS"])
	l.mu.Lock()
	if found := l.online[strings.ToLower(name)]; found != nil {
		info := l.playerInfo(found)
		// The user profile reads STAT from this reply (0x2f2724), not from gpro.
		info["PERS"], info["NAME"], info["STAT"] = found.persona, found.persona, found.record
		id := found.personaID
		l.mu.Unlock()
		info["RANK"] = l.worldRank(ctx, id)
		p.client.Send(aries.Reply("user", info))
		return
	}
	l.mu.Unlock()
	if finder, ok := l.env.Store.(personaFinder); ok && sharedPersona(name) {
		persona, found, err := finder.PersonaByName(ctx, name)
		if err != nil {
			l.storeFailure(p.client, "user", err)
			return
		}
		if found {
			saved, err := l.numbers(ctx, persona.ID)
			if err != nil {
				l.storeFailure(p.client, "user", err)
				return
			}
			p.client.Send(aries.Reply("user", map[string]string{"PERS": persona.Name, "NAME": persona.Name,
				"STAT": recordText(saved), "RANK": l.worldRank(ctx, persona.ID)}))
			return
		}
	}
	p.client.Send(aries.Reply("userimst", nil))
}

func (l *lobby) isOnline(p *player) bool {
	return p.persona != "" && l.online[strings.ToLower(p.persona)] == p
}

// localAddr is the LAN address the console reported with addr, or its socket address.
func (p *player) localAddr() string {
	if p.reported.IsValid() {
		return p.reported.String()
	}
	return p.client.Addr().String()
}
