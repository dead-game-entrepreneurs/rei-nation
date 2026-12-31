package nbastreetv3

import (
	"context"
	"fmt"
	"strings"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
)

// Flag fields are letters, one per set bit, from this alphabet (0x4e2360, 0x4e3238).
const flagAlphabet = "@ABCDEFGHIJKLMNOPQRSTUVWXYZ0123"

const (
	// flagPrivate marks a +msg as private; the UI then reads it as 'priv' (0x4d87e8).
	flagPrivate = 1 << 16
	// flagGameChat marks challenge lobby chat, sent privately to each player (0x2dac70).
	flagGameChat = 1 << 29
	// flagCommand marks a match command, such as a challenge, rather than chat (0x2d8c90).
	flagCommand = 1 << 30
	maxChatText = 255
)

func parseFlags(s string) uint32 {
	var v uint32
	for _, r := range s {
		if i := strings.IndexRune(flagAlphabet, r); i >= 0 {
			v |= 1 << i
		}
	}
	return v
}

func formatFlags(v uint32) string {
	var b strings.Builder
	for i := range len(flagAlphabet) {
		if v&(1<<i) != 0 {
			b.WriteByte(flagAlphabet[i])
		}
	}
	return b.String()
}

// message answers mesg. PRIV sends to one persona, otherwise to the sender's room.
// Recipients get +msg with N (sender), T (text) and F (flags), read at 0x2d8c14.
func (l *lobby) message(ctx context.Context, p *player, f map[string]string) {
	blocked := l.messageBlocked(ctx, p, personaValue(f["PRIV"]))
	l.mu.Lock()
	defer l.mu.Unlock()
	text := f["TEXT"]
	if !l.isOnline(p) || !wireText(text, maxChatText) {
		p.client.Send(aries.Reply("mesgfail", nil))
		return
	}
	flags := parseFlags(f["ATTR"])
	if target := personaValue(f["PRIV"]); target != "" {
		to := l.online[strings.ToLower(target)]
		if blocked && flags&flagCommand != 0 && strings.Contains(text, "challenge") {
			// The disc shows "<name> has ignored your challenge request." (0x2d99c0).
			p.client.Send(aries.Reply("mesg", nil))
			p.client.Send(chatFrame(target, "ignore", flagCommand|flagPrivate))
			return
		}
		if to == nil || blocked {
			p.client.Send(aries.Reply("mesgimst", nil))
			return
		}
		p.client.Send(aries.Reply("mesg", nil))
		// The sender prints its own line (0x2dad54). Match commands to oneself must still arrive.
		if to == p && flags&flagGameChat != 0 {
			return
		}
		if g := p.game; g != nil && !g.started && !g.openTo(to) {
			g.invited[to.personaID] = true
			to.client.Send(aries.Reply("+gam", g.record(nil)))
		}
		to.client.Send(chatFrame(p.persona, text, flags|flagPrivate))
		return
	}
	p.client.Send(aries.Reply("mesg", nil))
	msg := chatFrame(p.persona, text, flags&^flagPrivate)
	for _, member := range l.online {
		if member.room == p.room {
			member.client.Send(msg)
		}
	}
}

type contactStore interface {
	CanContact(context.Context, string, string) (bool, error)
}

// messageBlocked reports a block between p and target. Players in the same game still
// reach each other, because the clients set the match up with private messages.
func (l *lobby) messageBlocked(ctx context.Context, p *player, target string) bool {
	l.mu.Lock()
	to := l.online[strings.ToLower(target)]
	if l.contacts == nil || to == nil || to == p || !l.isOnline(p) || p.game != nil && p.game.index(to) >= 0 {
		l.mu.Unlock()
		return false
	}
	from, name := p.persona, to.persona
	l.mu.Unlock()
	allowed, err := l.contacts.CanContact(ctx, from, name)
	if err != nil {
		l.env.Log.Warn("could not check for a block", "error_type", fmt.Sprintf("%T", err))
	}
	return err != nil || !allowed
}

func chatFrame(from string, text string, flags uint32) aries.Frame {
	return aries.Reply("+msg", map[string]string{"N": from, "T": text, "F": formatFlags(flags)})
}
