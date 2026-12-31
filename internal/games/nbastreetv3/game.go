// Package nbastreetv3 implements the NBA Street V3 PS2 lobby. The client flow is
// described in docs/games/nbastreetv3/online-map.md.
package nbastreetv3

import (
	"context"
	"crypto/rsa"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/game"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/ssl2"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"
)

const (
	gameKey = "nbastreetv3"
	// lobbyPort is fixed by the disc's server list (SLUS-21126, 0x6027c8).
	lobbyPort = 21000
	// securePort is where the "*" server entry connects first (0x4d7e78).
	securePort = lobbyPort + 1
	// configDocument is the news document LobbyApi requests after skey (0x4d83e8).
	configDocument = "7"
)

func Definition() title.Definition {
	return title.Definition{
		Info: game.Info{Key: gameKey, Name: "NBA Street V3", Platform: "PS2", TCPPort: lobbyPort,
			AuxTCP: []uint16{securePort, webPort, peerPort, messengerPort}, UDP: []uint16{peerPort}},
		New: func(env title.Env) title.Runtime {
			l := &lobby{env: env, players: make(map[*aries.Client]*player), online: make(map[string]*player),
				games: make(map[int]*match), nextGame: 1, started: make(map[int64]*startedMatch)}
			l.rooms, l.nextRoom = newRooms()
			l.accounts, _ = env.Store.(storage.AccountManagementStore)
			l.profiles, _ = env.Store.(storage.ProfileStore)
			l.stats, _ = env.Store.(storage.MatchStatsStore)
			l.contacts, _ = env.Store.(contactStore)
			if env.UDP[peerPort] != nil && env.AuxTCP[peerPort] != nil {
				l.peers = newPeerRelay(env.PublicIP, env.UDP[peerPort], env.Relay, env.Log)
			}
			if store, ok := env.Store.(messengerStore); ok && env.AuxTCP[messengerPort] != nil {
				l.friends = newMessenger(l, store)
			}
			// The certificate is generated once per process and never written to disk.
			l.cert, l.key, l.certErr = ssl2.GenerateCertificate(sslName)
			return l
		},
		Serve: func(ctx context.Context, ln net.Listener, h title.Runtime) error {
			l := h.(*lobby)
			if l.certErr != nil {
				return l.certErr
			}
			return serveLobby(ctx, ln, l, "main", l.cert, l.key, l.env.Log)
		}}
}

type player struct {
	client    *aries.Client
	account   storage.Account
	persona   string
	personaID int64
	lastMade  string
	reported  netip.Addr
	record    string // The STAT list, which user records carry too.
	lkey      string
	room      *room
	game      *match
}

type lobby struct {
	env        title.Env
	mu         sync.Mutex
	players    map[*aries.Client]*player
	online     map[string]*player
	rooms      map[int]*room
	nextRoom   int
	games      map[int]*match
	nextGame   int
	started    map[int64]*startedMatch // Each persona's latest match, until the next one.
	resultMu   sync.Mutex              // Serializes stat updates that depend on the saved values.
	identityMu sync.Mutex              // Serializes persona selection and deletion.
	accounts   storage.AccountManagementStore
	profiles   storage.ProfileStore
	stats      storage.MatchStatsStore // Also holds the baller and settings text per persona.
	contacts   contactStore            // Nil when the store has no blocks.
	cert       []byte
	key        *rsa.PrivateKey
	certErr    error
	peers      *peerRelay // Nil when its port is unavailable.
	friends    *messenger // Nil when its port or store is unavailable.
}

func (l *lobby) Services() []service.Runner {
	var services []service.Runner
	if ln := l.env.AuxTCP[securePort]; ln != nil && l.certErr == nil {
		services = append(services, func(ctx context.Context) error {
			return serveLobby(ctx, ln, l, "secure", l.cert, l.key, l.env.Log)
		})
	}
	if ln := l.env.AuxTCP[webPort]; ln != nil {
		services = append(services, func(ctx context.Context) error {
			return service.ServeHTTP(ctx, ln, l)
		})
	}
	if l.peers != nil {
		services = append(services, func(ctx context.Context) error {
			return service.ServeHTTP(ctx, l.env.AuxTCP[peerPort], l.peers)
		}, func(ctx context.Context) error {
			return service.ServeUDP(ctx, l.env.UDP[peerPort], l.peers.receive)
		})
	}
	if l.friends != nil {
		services = append(services, func(ctx context.Context) error {
			opts := messengerOptions
			opts.Log, opts.Listener = l.env.Log, "messenger"
			return aries.ServeWithOptions(ctx, l.env.AuxTCP[messengerPort], l.friends, opts)
		})
		if l.env.Presence != nil {
			services = append(services, l.env.Presence.Follow(gameKey, l.friends.remotePresence))
		}
	}
	return services
}

func (l *lobby) Handle(ctx context.Context, c *aries.Client, f aries.Frame) {
	fields := f.Fields()
	switch f.Tag {
	case "~png":
		return
	case "@tic":
		// The client offers RC4+MD5-V2. An empty reply leaves the lobby in plaintext, as for NASCAR.
		c.Send(aries.Reply("@tic", nil))
		return
	case "@dir":
		c.Send(aries.Reply("@dir", map[string]string{"ADDR": l.env.PublicIP.String(), "PORT": strconv.Itoa(int(l.env.Info.TCPPort))}))
		return
	case "skey":
		c.Send(aries.Reply("skey", map[string]string{"SKEY": "$" + aries.SSC2Key}))
		return
	case "news":
		l.news(c, fields["NAME"])
		return
	case "onln":
		// EASO_LOBBY.SendKeepAlive (0x342408) sends onln from long menus such as
		// account creation and drops the lobby when no reply comes within CONNT.
		c.Send(aries.Reply("onln", nil))
		return
	}
	logFields(ctx, c, f.Tag, fields)

	l.mu.Lock()
	p := l.players[c]
	if p == nil {
		p = &player{client: c}
		l.players[c] = p
	}
	l.mu.Unlock()

	switch f.Tag {
	case "addr":
		l.mu.Lock()
		if a, err := netip.ParseAddr(fields["ADDR"]); err == nil && a.Is4() {
			p.reported = a
		}
		l.mu.Unlock()
		c.Send(aries.Reply("addr", nil))
	case "acct":
		l.createAccount(ctx, c, fields)
	case "auth":
		l.authenticate(ctx, p, fields)
	case "cper":
		l.createPersona(ctx, p, fields)
	case "dper":
		l.deletePersona(ctx, p, fields["PERS"])
	case "pers":
		l.selectPersona(ctx, p, fields["PERS"])
	case "sele":
		l.subscribe(p, f.Body)
	case "gpro":
		l.profile(ctx, p, fields["PERS"])
	case "usld":
		l.loadSettings(ctx, p)
	case "ussv":
		l.saveSettings(ctx, p, f.Body)
	case "cbal":
		l.createBaller(ctx, p, f.Body)
	case "gbal":
		l.loadBaller(ctx, p)
	case "mesg":
		l.message(ctx, p, fields)
	case "ccrt":
		l.saveLines(ctx, p, "ccrt", courtKey, "COURT", courtFields, f.Body)
	case "ctms":
		l.saveLines(ctx, p, "ctms", teamsKey, "TEAMS", map[string]bool{"TEAMS": true}, f.Body)
	case "ctbk":
		// Sent after every match. The client never asks for the trick book back.
		l.saveLines(ctx, p, "ctbk", trickKey, "TRCKBK", map[string]bool{"TRCKBK": true}, f.Body)
	case "rank":
		l.reportMatch(ctx, p, fields)
	case "cate":
		l.categories(p, fields)
	case "snap":
		l.ranking(ctx, p, fields)
	case "gcrt":
		l.loadCourt(ctx, p, fields["PERS"])
	case "user":
		if _, ok := fields["PERS"]; ok {
			l.lookupUser(ctx, p, fields)
		} else {
			l.accountDetails(ctx, p, fields["NAME"])
		}
	case "move":
		l.move(p, fields)
	case "room":
		l.createRoom(p, fields)
	case "kick":
		l.kick(p, fields)
	case "gsea":
		l.searchGames(p, fields)
	case "gcre":
		l.createGame(p, fields)
	case "gjoi":
		l.joinGame(p, fields)
	case "gqwk":
		l.quickGame(p, fields)
	case "glea", "gdel":
		l.leaveGameCommand(p, f.Tag)
	case "gset":
		l.setGame(p, fields)
	case "gsta":
		l.startGame(p)
	case "uatr":
		// Messenger hardware attributes (HWFLAG, HWMASK, 0x4f735c). Nothing reads them back yet.
		c.Send(aries.Reply("uatr", nil))
	case "edit":
		l.editAccount(ctx, p, fields)
	case "rept":
		l.feedback(ctx, p, fields)
	case "lost":
		l.recoverAccount(ctx, p, fields)
	default:
		// Unknown commands get no reply so retail tests show what the menus send next.
		c.Log().Info("command not implemented", "command", f.Tag)
	}
}

func (l *lobby) Disconnected(c *aries.Client) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if p := l.players[c]; p != nil {
		l.dropFromGame(p)
		l.leaveRoom(p)
		if key := strings.ToLower(p.persona); p.persona != "" && l.online[key] == p {
			delete(l.online, key)
		}
		delete(l.players, c)
	}
}

// news answers the config document with the keys read at 0x341340.
// Other documents carry the Online News text.
func (l *lobby) news(c *aries.Client, name string) {
	tag := "news"
	if len(name) == 1 && name[0] >= '0' && name[0] <= '9' {
		tag = "newsnew" + name
	}
	if name == configDocument {
		c.Send(aries.Reply(tag, l.configSettings()))
		return
	}
	reply := aries.Reply(tag, nil)
	reply.Body = "News=Welcome back to NBA Street V3!"
	c.Send(reply)
}

// configSettings repeats the retail timeouts and points the client at this server. The
// keys are listed under "news NAME=7 config keys" in online-map.md.
func (l *lobby) configSettings() map[string]string {
	settings := map[string]string{
		"TSTT": "30", "MNGT": "30", "CONNT": "30", "LFREQ": "30", "RFREQ": "30",
		"KEYPT": "20", "CHATN": "40",
		"STARTING_REP": strconv.Itoa(startingRep), // A new baller's Rep on the client (0x2e64dc).
		// Pauses per player and match (0x2eb4e8). Without it the pause menu, and so Quit, never opens.
		"MAX_PAUSE": strconv.Itoa(maxPauses),
	}
	if l.env.AuxTCP[webPort] != nil {
		settings["TOS_URL"] = l.webURL("/tos.txt")
		settings["PRIVACY_URL"] = l.webURL("/privacy.txt")
		settings["FAQ_URL"] = l.webURL("/faq.txt")
		settings["NEWS_URL"] = l.webURL("/news.txt")
	}
	if l.peers != nil {
		settings["MANG"] = l.env.PublicIP.String()
		settings["MANGP"] = strconv.Itoa(peerPort)
	}
	if l.friends != nil {
		settings["BUDDY_SERVER"] = l.env.PublicIP.String()
		settings["BUDDY_PORT"] = strconv.Itoa(messengerPort)
		settings["CONTEXT"] = "NBASTREET3"
	}
	return settings
}

// logFields records field names at debug, never values.
func logFields(ctx context.Context, c *aries.Client, tag string, fields map[string]string) {
	if len(fields) == 0 || !c.Log().Enabled(ctx, slog.LevelDebug) {
		return
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		// glea and gdel send an uncleared buffer before their first key.
		if k = printable(k); k != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	c.Log().Debug("command fields", "tag", tag, "fields", strings.Join(keys, ","))
}

func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r <= ' ' || r > '~' {
			return -1
		}
		return r
	}, s)
}

func (l *lobby) subscribe(p *player, body string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	p.client.Send(aries.SpaceReply("sele", map[string]string{"MORE": "0", "SLOTS": "4", "STATS": "0"}))
	if p.persona == "" || l.online[strings.ToLower(p.persona)] != p {
		return
	}
	for field := range strings.FieldsSeq(body) {
		switch strings.ToUpper(field) {
		case "ROOMS=1":
			l.listRooms(p)
		case "GAMES=1":
			for _, g := range l.gamesFor(p) {
				p.client.Send(aries.Reply("+gam", g.record(nil)))
			}
			l.listRoomGames(p)
		}
	}
}

func (l *lobby) storeFailure(c *aries.Client, tag string, err error) {
	// Database errors can include query parameters. Keep them out of normal logs.
	l.env.Log.Warn("identity operation failed", "command", tag, "error_type", fmt.Sprintf("%T", err))
	c.Send(aries.Reply(tag+"fail", nil))
}
