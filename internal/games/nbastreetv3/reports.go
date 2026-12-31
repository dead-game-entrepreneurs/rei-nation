package nbastreetv3

import (
	"context"
	"fmt"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
)

// complaints maps each feedback TYPE the menu offers (rptuser.const) to whether it is a
// complaint. player_reports counts complaints only, so praise is logged but not saved.
var complaints = map[string]bool{
	"honest": false, "goodsession": false, "badname": true, "cheating": true, "screaming": true,
	"harassment": true, "language": true, "racist": true, "disruptive": true,
}

// feedback answers rept (0x32bdac). The menu waits for a reply without a timeout, so every
// path answers, and an unknown player gets the same reply as a known one.
func (l *lobby) feedback(ctx context.Context, p *player, f map[string]string) {
	l.mu.Lock()
	live, source, account := l.isOnline(p), p.persona, p.account.ID
	l.mu.Unlock()
	if !live {
		p.client.Send(aries.Reply("reptmaut", nil))
		return
	}
	defer p.client.Send(aries.Reply("rept", nil))
	target, kind := personaValue(f["PERS"]), nameValue(f["TYPE"])
	complaint, known := complaints[kind]
	if !known || !sharedPersona(target) {
		return
	}
	p.client.Log().Info("player feedback", "persona", target, "type", kind)
	if reports, ok := l.env.Store.(storage.ReportStore); ok && complaint {
		if _, err := reports.ReportPlayer(ctx, gameKey, account, source, target); err != nil {
			l.env.Log.Warn("could not save player report", "error_type", fmt.Sprintf("%T", err))
		}
	}
}
