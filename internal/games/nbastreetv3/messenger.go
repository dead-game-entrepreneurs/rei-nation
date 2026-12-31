package nbastreetv3

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
)

const (
	messengerPort = 21003 // BUDDY_PORT, the adapter's own choice.
	// messengerTitle is compared between players to tell a cross-game invite.
	messengerTitle = "NBA STREET V3"
	maxFriends     = 100
	maxMessage     = 255
	maxRecipients  = 20
	maxFound       = 20
	// introduceDelay lets the disc list an unknown inviter before the invite names them.
	introduceDelay = time.Second
	storeTimeout   = 2 * time.Second // For store calls outside a request.
)

// The disc sends nothing during a match and then goes on without a new AUTH, so a
// signed-in socket has no idle limit. TCP keepalive finds lost players.
var messengerOptions = aries.ServeOptions{Heartbeat: "PING", IdleTimeout: -1, AuthTimeout: 30 * time.Second}

// Flags in ATTR on a roster entry (0x4f02b0). An accepted friend has none.
const (
	requestReceived = "R"
	requestSent     = "S"
)

// presenceFields are the PSET fields a friend reads back in PGET (0x4f0778).
var presenceFields = []string{"SHOW", "PROD", "STAT", "EXTR", "EX", "ATTR", "P"}

type messengerStore interface {
	storage.MessengerStore
	storage.FriendStore
}

// messenger is the friends, messages and invites service. The disc opens its own
// plaintext socket to it after signing in to the lobby (0x4f1f10).
type messenger struct {
	lobby   *lobby
	store   messengerStore
	mu      sync.Mutex
	clients map[*aries.Client]*friendClient
	online  map[string]*friendClient // By stored persona name.
	invites map[invite]*inviteState
}

type friendClient struct {
	conn     *aries.Client
	name     string
	presence map[string]string    // Nil until the first PSET.
	watch    map[string]watchKind // Whose presence this client gets.
	known    map[string]bool      // Who the disc has in its roster.
	// introduced is when an invite put a player in the roster.
	introduced map[string]time.Time
	mailable   bool // Set once both rosters are loaded.
}

type watchKind int

const (
	watchFriend watchKind = iota + 1 // Ends with the friendship.
	watchDirect                      // Asked for by name (PADD) or by an invite.
)

// watchFriend keeps a direct watch, which outlives the friendship.
func (c *friendClient) watchFriend(name string) {
	if c.watch[name] == 0 {
		c.watch[name] = watchFriend
	}
}

type invite struct{ from, to string }

type inviteState struct{ accepted bool }

func newMessenger(l *lobby, store messengerStore) *messenger {
	return &messenger{lobby: l, store: store, clients: make(map[*aries.Client]*friendClient),
		online: make(map[string]*friendClient), invites: make(map[invite]*inviteState)}
}

func (m *messenger) Handle(ctx context.Context, conn *aries.Client, f aries.Frame) {
	if f.Tag == "PING" || f.Tag == "~png" {
		return
	}
	fields := f.Fields()
	if f.Tag == "AUTH" {
		m.signIn(conn, fields)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	user := m.clients[conn]
	// The disc matches each reply to its request by ID.
	reply := map[string]string{"ID": strconv.Itoa(atoiDefault(fields["ID"], 0))}
	if user == nil {
		conn.Send(aries.Reply(f.Tag+"auth", reply))
		return
	}
	code := ""
	var refused []string
	switch f.Tag {
	case "PSET":
		m.setPresence(user, fields)
		reply = nil
	case "RGET":
		m.roster(ctx, user, fields, reply)
		return
	case "USCH":
		m.search(ctx, user, fields, reply)
		return
	case "PADD", "PDEL":
		m.watchPlayer(ctx, user, f.Tag == "PADD", fields["USER"])
		return
	case "RADM", "RADD", "RDEM", "RDEL", "RRSP":
		m.changeRoster(ctx, user, f.Tag, fields, reply)
		return
	case "SEND", "BRDC":
		code, refused = m.send(ctx, user, fields)
	case "GINV":
		code = m.sendInvite(ctx, user, fields)
	case "GRSP":
		code = m.answerInvite(ctx, user, fields)
	case "GRVK":
		code = m.revokeInvite(ctx, user, fields)
	case "EPGT":
		reply["ADDR"], reply["ENAB"] = "", "F"
	case "EPST":
		code = "fail" // Mail forwarding does not exist here.
	case "DISC":
		m.remove(user)
		conn.CloseWithReason("client sent DISC")
		return
	default:
		conn.Log().Info("command not implemented", "command", f.Tag)
		return
	}
	conn.Send(aries.Reply(f.Tag+code, reply))
	if len(refused) > 0 {
		m.notifyRefused(user, refused)
	}
}

// signIn accepts the lobby key of a player who is signed in to the lobby.
func (m *messenger) signIn(conn *aries.Client, f map[string]string) {
	key := f["LKEY"]
	if key == "" {
		key = f["PASS"] // The disc renames a key that does not start with "$" (0x4f20d0).
	}
	key = strings.ToLower(strings.TrimPrefix(strings.Trim(key, `" `), "$"))
	name := m.lobby.keyOwner(key)
	if name == "" {
		conn.Log().Info("messenger auth refused", "key_length", len(key))
		conn.Send(aries.Reply("AUTHauth", nil))
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if conn.Closed() {
		return
	}
	if user := m.clients[conn]; user != nil && user.name != name {
		m.remove(user)
	}
	if m.clients[conn] == nil {
		if prior := m.online[name]; prior != nil {
			m.remove(prior)
			prior.conn.CloseWithReason("replaced by Messenger sign-in")
		}
		user := &friendClient{conn: conn, name: name, watch: make(map[string]watchKind), known: make(map[string]bool),
			introduced: make(map[string]time.Time)}
		m.clients[conn], m.online[name] = user, user
	}
	conn.ClearInitialReadDeadline()
	conn.Send(aries.Reply("AUTH", map[string]string{"TITL": messengerTitle}))
	conn.Log().Info("messenger auth", "persona", name)
}

// keyOwner finds the persona with a lobby key. NASCAR's disc sends only the start of
// its key, so a prefix of 128 bits is enough.
func (l *lobby) keyOwner(key string) string {
	if len(key) < 32 {
		return ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, p := range l.online {
		if len(key) <= len(p.lkey) && subtle.ConstantTimeCompare([]byte(p.lkey[:len(key)]), []byte(key)) == 1 {
			return p.persona
		}
	}
	return ""
}

func (m *messenger) Disconnected(conn *aries.Client) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if user := m.clients[conn]; user != nil {
		m.remove(user)
	}
}

// personaDeleted closes the Messenger session of a deleted persona.
func (m *messenger) personaDeleted(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if user := m.online[name]; user != nil {
		m.remove(user)
		user.conn.CloseWithReason("persona deleted")
	}
}

func (m *messenger) remove(user *friendClient) {
	delete(m.clients, user.conn)
	if m.online[user.name] != user {
		return
	}
	delete(m.online, user.name)
	m.endInvites(user.name, "")
	m.publish(user.name)
}

// endInvites takes back and declines a player's invites, only those with other if it is set.
func (m *messenger) endInvites(name, other string) {
	for i, state := range m.invites {
		sent := i.from == name && (other == "" || i.to == other)
		received := i.to == name && (other == "" || i.from == other)
		if !sent && !received {
			continue
		}
		delete(m.invites, i)
		switch {
		case state.accepted:
		case sent:
			m.notifyInvite(i.to, "R", "HOST", name, nil)
		default:
			m.notifyInvite(i.from, "D", "USER", name, nil)
		}
	}
}

func (m *messenger) failed(action string, err error) {
	m.lobby.env.Log.Warn("messenger store failed", "action", action, "error_type", fmt.Sprintf("%T", err))
}

func (m *messenger) setPresence(user *friendClient, f map[string]string) {
	user.presence = map[string]string{"TITL": messengerTitle}
	for _, key := range presenceFields {
		if v := f[key]; v != "" && wireText(v, 255) {
			user.presence[key] = v
		}
	}
	m.publish(user.name)
}

// localPresence is a persona's status in this title, nil when it has none.
func (m *messenger) localPresence(name string) map[string]string {
	if user := m.online[name]; user != nil {
		return user.presence
	}
	return nil
}

// remotePresence follows a persona's status in another title while it has none here.
func (m *messenger) remotePresence(ctx context.Context, name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.localPresence(name) != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	status := m.status(name)
	for _, viewer := range m.online {
		if viewer.watch[name] != 0 {
			m.pushPresence(ctx, viewer, name, status)
		}
	}
}

// publish shares a persona's presence with everyone who watches it and with other titles.
func (m *messenger) publish(name string) {
	m.lobby.env.Presence.Set(gameKey, name, m.localPresence(name))
	ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
	defer cancel()
	status := m.status(name)
	for _, viewer := range m.online {
		if viewer.watch[name] != 0 {
			m.pushPresence(ctx, viewer, name, status)
		}
	}
}

// pushPresence sends a status to a viewer who may still see it, or else offline (see "Messenger"
// in online-map.md). The caller reads status once, so what is sent is what was checked.
func (m *messenger) pushPresence(ctx context.Context, viewer *friendClient, name string, status map[string]string) {
	if status != nil {
		allowed, err := m.mayWatch(ctx, viewer, name)
		if err != nil {
			m.failed("watch", err)
			return
		}
		if !allowed {
			delete(viewer.watch, name)
			viewer.conn.Send(aries.Reply("PGET", offline(name)))
			return
		}
	}
	sendPresence(viewer, name, status)
}

func (m *messenger) mayWatch(ctx context.Context, viewer *friendClient, name string) (bool, error) {
	if viewer.watch[name] == watchDirect {
		return m.store.CanContact(ctx, viewer.name, name)
	}
	state, err := m.store.FriendState(ctx, viewer.name, name)
	return state == storage.FriendAccepted, err
}

// status is a persona's presence here or else in another title, nil when it is offline.
func (m *messenger) status(name string) map[string]string {
	if local := m.localPresence(name); local != nil {
		return local
	}
	if elsewhere, ok := m.lobby.env.Presence.Elsewhere(gameKey, name); ok {
		return elsewhere.Fields
	}
	return nil
}

func offline(name string) map[string]string {
	return map[string]string{"USER": name, "SHOW": "DISC", "TITL": messengerTitle}
}

func sendPresence(viewer *friendClient, name string, status map[string]string) {
	fields := offline(name)
	maps.Copy(fields, status)
	viewer.conn.Send(aries.Reply("PGET", fields))
}

func (m *messenger) watchBoth(a, b string) {
	for _, pair := range [][2]string{{a, b}, {b, a}} {
		if viewer := m.online[pair[0]]; viewer != nil {
			viewer.watchFriend(pair[1])
			viewer.known[pair[1]] = true
			sendPresence(viewer, pair[1], m.status(pair[1]))
		}
	}
}

// roster answers RGET for the friends (LIST=B) or the blocked players (LIST=I).
func (m *messenger) roster(ctx context.Context, user *friendClient, f, reply map[string]string) {
	var friends []storage.Friend
	var err error
	blocked := f["LIST"] == "I"
	if blocked {
		var names []string
		names, err = m.store.Roster(ctx, user.name, "I")
		for _, name := range names {
			friends = append(friends, storage.Friend{Name: name})
		}
	} else {
		friends, err = m.store.Friends(ctx, user.name)
	}
	if err != nil {
		m.failed("roster", err)
		friends = nil // An error reply would leave the disc waiting for its list.
	}
	reply["SIZE"] = strconv.Itoa(len(friends))
	user.conn.Send(aries.Reply("RGET", reply))
	for _, friend := range friends {
		attr := ""
		switch friend.State {
		case storage.FriendIncoming:
			attr = requestReceived
		case storage.FriendOutgoing:
			attr = requestSent
		}
		user.known[friend.Name] = true
		user.conn.Send(aries.Reply("ROST", map[string]string{"ID": reply["ID"], "USER": friend.Name, "GROUP": "", "ATTR": attr}))
	}
	if !blocked {
		for _, friend := range friends {
			if friend.State == storage.FriendAccepted {
				user.watchFriend(friend.Name)
				sendPresence(user, friend.Name, m.status(friend.Name))
			}
		}
		return
	}
	// The disc asks for the friends first, so by now it knows who its messages are from.
	if !user.mailable {
		mail, err := m.store.Mailbox(ctx, gameKey, user.name)
		if err != nil {
			m.failed("mailbox", err)
			return // The next roster request tries again.
		}
		user.mailable = true
		for _, message := range mail {
			if !message.Delivered {
				m.deliver(user, message)
			}
		}
	}
}

// search answers USCH with one USER per match (0x4f1b50).
func (m *messenger) search(ctx context.Context, user *friendClient, f, reply map[string]string) {
	prefix := personaValue(strings.TrimRight(nameValue(f["USER"]), "* "))
	var names []string
	if personaPrefix(prefix) {
		var err error
		if names, err = m.store.SearchPersonas(ctx, prefix, maxFound+1); err != nil {
			m.failed("search", err)
		}
		names = slices.DeleteFunc(names, func(name string) bool { return name == user.name })
		names = names[:min(len(names), maxFound)]
	}
	reply["SIZE"] = strconv.Itoa(len(names))
	user.conn.Send(aries.Reply("USCH", reply))
	for _, name := range names {
		user.conn.Send(aries.Reply("USER", map[string]string{"ID": reply["ID"], "USER": name}))
	}
}

func personaPrefix(s string) bool {
	return s != "" && wireText(s, 32) && !strings.ContainsAny(s, "*?/@")
}

// find resolves a USER field to another player.
func (m *messenger) find(ctx context.Context, user *friendClient, field string) (string, bool) {
	name, _, _ := strings.Cut(nameValue(field), "/")
	name, _, _ = strings.Cut(name, "@")
	name = personaValue(name)
	if !sharedPersona(name) {
		return "", false
	}
	persona, found, err := m.store.PersonaByName(ctx, name)
	if err != nil {
		m.failed("lookup", err)
	}
	return persona.Name, found && err == nil && persona.Name != user.name
}

// contact is find for a player who has not blocked this one, or been blocked.
func (m *messenger) contact(ctx context.Context, user *friendClient, field string) (string, bool) {
	other, found := m.find(ctx, user, field)
	if !found {
		return "", false
	}
	allowed, err := m.store.CanContact(ctx, user.name, other)
	if err != nil {
		m.failed("contact", err)
	}
	return other, allowed && err == nil
}

// watchPlayer handles PADD and PDEL, which the disc uses for opponents who are not friends.
func (m *messenger) watchPlayer(ctx context.Context, user *friendClient, add bool, field string) {
	tag, lookup := "PDEL", m.find
	if add {
		tag, lookup = "PADD", m.contact
	}
	other, found := lookup(ctx, user, field)
	user.conn.Send(aries.Reply(tag, nil)) // The disc reads a body as an error (0x4f3a60).
	switch {
	case !found:
	case !add:
		delete(user.watch, other)
		delete(user.known, other)
	case len(user.watch) < 2*maxFriends:
		user.watch[other], user.known[other] = watchDirect, true
		sendPresence(user, other, m.status(other))
	}
}

func (m *messenger) changeRoster(ctx context.Context, user *friendClient, tag string, f, reply map[string]string) {
	other, found := m.find(ctx, user, f["USER"])
	if !found {
		user.conn.Send(aries.Reply(tag+"user", reply))
		return
	}
	blocked, answer := f["LIST"] == "I", f["ANSW"]
	var action string
	var changed bool
	var err error
	switch {
	case tag == "RADD" && blocked, tag == "RRSP" && answer == "B":
		action = "block"
		if changed, err = m.store.ChangeBuddy(ctx, user.name, other, action); err != nil {
			break
		}
		m.endInvites(user.name, other)
		m.forget(user.name, other)
		if tag == "RRSP" {
			m.notifyRoster(user.name, other, "A", "") // Redraws the list, as for an accepted request.
		}
	case tag == "RDEL" && blocked:
		action = "unblock"
		changed, err = m.store.ChangeBuddy(ctx, user.name, other, action)
	case tag == "RADM" || tag == "RADD":
		var state storage.FriendState
		state, err = m.store.RequestFriend(ctx, user.name, other)
		action, changed = "request", err == nil
		switch {
		case err != nil:
		case state == storage.FriendAccepted:
			// They had already asked, so both entries turn into friends.
			action = "accept"
			m.notifyRoster(user.name, other, "A", "")
			m.notifyRoster(other, user.name, "A", "")
			m.watchBoth(user.name, other)
		default:
			user.known[other] = true
			m.notifyRoster(other, user.name, "A", requestReceived)
		}
	case tag == "RRSP":
		action = "decline"
		if answer == "Y" {
			action = "accept"
		}
		changed, err = m.store.AnswerFriend(ctx, user.name, other, answer == "Y")
		switch {
		case !changed:
		case answer == "Y":
			// The disc marks its own entry as a friend but redraws the list only on RNOT (0x4f37a8).
			m.notifyRoster(user.name, other, "A", "")
			m.notifyRoster(other, user.name, "A", "")
			m.watchBoth(user.name, other)
		default:
			m.forget(user.name, other)
		}
	default: // RDEM takes back a request and RDEL ends a friendship.
		action = "remove"
		if changed, err = m.store.ChangeBuddy(ctx, user.name, other, action); err == nil {
			m.forget(user.name, other)
		}
	}
	if err != nil {
		if !errors.Is(err, storage.ErrFriendUnavailable) && !errors.Is(err, storage.ErrBlockUnavailable) {
			m.failed(tag, err)
		}
		user.conn.Send(aries.Reply(tag+"user", reply))
		return
	}
	if changed {
		user.conn.Log().Info("roster changed", "action", action, "persona", user.name, "other", other)
	}
	reply["FUSR"] = other
	user.conn.Send(aries.Reply(tag, reply))
}

// forget ends a friendship or request on the other player's screen. The disc that
// asked has already removed its own entry (0x4f29e4).
func (m *messenger) forget(name, other string) {
	if user := m.online[name]; user != nil {
		delete(user.watch, other)
		delete(user.known, other)
	}
	if to := m.online[other]; to != nil {
		delete(to.watch, name)
		delete(to.known, name)
		m.notifyRoster(other, name, "D", "")
	}
}

// notifyRoster changes one entry of a player's roster: A adds or updates, D deletes (0x4f1978).
func (m *messenger) notifyRoster(to, about, change, attr string) {
	if user := m.online[to]; user != nil {
		if change == "A" {
			user.known[about] = true
		}
		user.conn.Send(aries.Reply("RNOT", map[string]string{"USER": about, "CHNG": change, "ATTR": attr, "GROUP": ""}))
	}
}

// notifyRefused tells the sender about a block, because the disc has no error text for one.
// NOREPLY shows it as from "EA Admin", see "Messenger" in online-map.md.
func (m *messenger) notifyRefused(user *friendClient, names []string) {
	stamp := strconv.FormatInt(time.Now().Unix(), 10)
	for _, name := range names {
		user.conn.Send(aries.Reply("RECV", map[string]string{
			"USER": "EA_ADMIN", "TYPE": "C", "NOREPLY": "1", "TIME": stamp, "SECS": stamp,
			"BODY": `"Your message to ` + name + ` was not delivered. One of you has blocked the other."`,
		}))
	}
}

// recipients splits USER at its commas, unless all of it names one persona: TSFP allows a
// comma in a name. It reports false when the store could not tell.
func (m *messenger) recipients(ctx context.Context, user *friendClient, field string) ([]string, bool) {
	names := strings.Split(field, ",")
	whole := nameValue(field)
	if i := strings.IndexAny(whole, "/@"); i > strings.LastIndex(whole, ",") {
		whole = whole[:i]
	}
	whole = personaValue(whole)
	if len(names) == 1 || !sharedPersona(whole) {
		return names, true
	}
	persona, found, err := m.store.PersonaByName(ctx, whole)
	if err != nil {
		m.failed("lookup", err)
		return nil, false
	}
	if found && persona.Name != user.name {
		return []string{field}, true
	}
	return names, true
}

// send stores a message for each recipient and delivers it to those online. It also returns
// the recipients that a block keeps the message from.
func (m *messenger) send(ctx context.Context, user *friendClient, f map[string]string) (code string, refused []string) {
	body, kind := f["BODY"], f["TYPE"]
	if kind == "" {
		kind = "C"
	}
	if body == "" || !wireText(body, maxMessage) || !wireText(kind, 8) {
		return "fail", nil
	}
	names, ok := m.recipients(ctx, user, f["USER"])
	if !ok || len(names) > maxRecipients {
		return "fail", nil
	}
	sent := 0
	for _, field := range names {
		other, found := m.find(ctx, user, field)
		if !found {
			continue
		}
		allowed, err := m.store.CanContact(ctx, user.name, other)
		if err != nil {
			m.failed("contact", err)
			continue
		}
		if !allowed {
			refused = append(refused, other)
			continue
		}
		mail, queued, err := m.store.QueueMail(ctx, gameKey, storage.Mail{From: user.name, To: other, Kind: kind, Body: body})
		if err != nil {
			m.failed("message", err)
			continue
		}
		if !queued {
			if len(names) == 1 {
				return "full", nil
			}
			continue
		}
		sent++
		user.conn.Log().Info("message queued", "message_id", mail.ID, "from", user.name, "to", other)
		if to := m.online[other]; to != nil && to.mailable {
			m.deliver(to, mail)
		}
	}
	if sent == 0 && len(refused) == 0 {
		return "user", nil
	}
	return "", refused
}

func (m *messenger) deliver(to *friendClient, mail storage.Mail) {
	stamp := strconv.FormatInt(mail.Sent.Unix(), 10)
	to.conn.SendAfter(aries.Reply("RECV", map[string]string{
		"USER": mail.From, "TYPE": mail.Kind, "BODY": mail.Body, "TIME": stamp, "SECS": stamp,
	}), func() {
		to.conn.Log().Info("message delivered", "message_id", mail.ID, "from", mail.From, "to", mail.To)
		ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
		defer cancel()
		if err := m.store.AckMail(ctx, gameKey, mail.To, mail.ID); err != nil {
			m.failed("acknowledge", err)
		}
	})
}

// notifyInvite sends GNOT. TYPE is I invite, R revoke (both read HOST), A accept or D decline (USER, 0x4f1790).
func (m *messenger) notifyInvite(to, kind, field, name string, extra map[string]string) {
	user := m.online[to]
	if user == nil {
		return
	}
	fields := map[string]string{"TYPE": kind, field: name}
	for _, key := range []string{"TITL", "SESS"} {
		if v := extra[key]; v != "" && wireText(v, 100) {
			fields[key] = v
		}
	}
	user.conn.Send(aries.Reply("GNOT", fields))
}

func (m *messenger) sendInvite(ctx context.Context, user *friendClient, f map[string]string) string {
	other, found := m.contact(ctx, user, f["USER"])
	to := m.online[other]
	if !found || to == nil {
		return "user"
	}
	i, state := invite{user.name, other}, &inviteState{}
	m.invites[i] = state
	introduce := !to.known[user.name]
	user.conn.Log().Info("invite sent", "introduced", introduce)
	if introduce {
		// The disc drops an invite from anyone outside its roster, so list the inviter without a flag first.
		to.known[user.name], to.watch[user.name] = true, watchDirect
		to.introduced[user.name] = time.Now()
		to.conn.Send(aries.Reply("ROST", map[string]string{"ID": "0", "USER": user.name, "GROUP": "", "ATTR": ""}))
		sendPresence(to, user.name, m.status(user.name))
	}
	wait := introduceDelay - time.Since(to.introduced[user.name])
	if wait <= 0 {
		m.notifyInvite(other, "I", "HOST", user.name, f)
		return ""
	}
	time.AfterFunc(wait, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.invites[i] != state || state.accepted {
			return // Answered, taken back or replaced by a newer invite.
		}
		ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
		defer cancel()
		if allowed, err := m.store.CanContact(ctx, i.from, other); err != nil {
			m.failed("contact", err)
		} else if allowed {
			m.notifyInvite(other, "I", "HOST", i.from, f)
		}
	})
	return ""
}

func (m *messenger) answerInvite(ctx context.Context, user *friendClient, f map[string]string) string {
	other, allowed := m.contact(ctx, user, f["USER"])
	i := invite{other, user.name}
	if _, open := m.invites[i]; !open || f["ANSW"] == "Y" && !allowed {
		return "user"
	}
	user.conn.Log().Info("invite answered", "accepted", f["ANSW"] == "Y")
	switch f["ANSW"] {
	case "Y":
		m.invites[i].accepted = true
		m.notifyInvite(other, "A", "USER", user.name, f)
	case "R": // Taken back after accepting.
		delete(m.invites, i)
		m.notifyInvite(other, "R", "HOST", user.name, f)
	default:
		delete(m.invites, i)
		m.notifyInvite(other, "D", "USER", user.name, f)
	}
	return ""
}

func (m *messenger) revokeInvite(ctx context.Context, user *friendClient, f map[string]string) string {
	other, _ := m.find(ctx, user, f["USER"])
	i := invite{user.name, other}
	if _, open := m.invites[i]; open {
		delete(m.invites, i)
		m.notifyInvite(other, "R", "HOST", user.name, f)
	}
	return ""
}
