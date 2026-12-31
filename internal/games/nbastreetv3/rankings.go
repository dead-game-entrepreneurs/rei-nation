package nbastreetv3

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
)

const (
	boardRows  = 100 // The menu calls the full list the Top 100.
	maxBuddies = 100
)

type boardColumn struct {
	title, key string
}

// A boardIndex is one list in the leaderboard menu. Each variation sorts it by another stat.
type boardIndex struct {
	name       string
	variations []boardColumn
	columns    []boardColumn
}

type boardCategory struct {
	name    string
	indexes []boardIndex
}

// boardCategories are this adapter's own, because retail's lists are unknown. The menu
// opens the first category and switches only between its indexes and variations.
var boardCategories = func() []boardCategory {
	// Rep comes first because the disc says that it raises a player's standing here.
	indexes := []boardIndex{{"World Challenge", []boardColumn{{"Rep", repKey}, {"Wins", "wwin"}},
		[]boardColumn{{"Rep", repKey}, {"Wins", "wwin"}, {"Losses", "wloss"}}}}
	for _, s := range []struct{ name, key string }{
		{"Trick Points", "tricks"}, {"Dunks", "dunks"}, {"Blocks", "blocks"},
		{"Steals", "steals"}, {"Rebounds", "boards"}, {"Gamebreakers", "gamebreakers"},
	} {
		total, best := boardColumn{"Total", s.key}, boardColumn{"Best Game", bestKey(s.key)}
		indexes = append(indexes, boardIndex{s.name, []boardColumn{total, best},
			[]boardColumn{total, best, {"Games", "games"}}})
	}
	return []boardCategory{{"Rankings", indexes}}
}()

// categories answers cate. R nests names and counts in one comma list (0x4defc8).
func (l *lobby) categories(p *player, f map[string]string) {
	var list []string
	indexes, variations := 0, 0
	for _, c := range boardCategories {
		list = append(list, c.name, strconv.Itoa(len(c.indexes)))
		for _, index := range c.indexes {
			list = append(list, index.name, strconv.Itoa(len(index.variations)))
			for _, v := range index.variations {
				list = append(list, v.title, strconv.Itoa(variations), "0")
				variations++
			}
			indexes++
		}
	}
	// VIEW comes from the menu script, up to 11 characters.
	l.env.Log.Info("rankings opened", "view", f["VIEW"][:min(len(f["VIEW"]), 11)])
	p.client.Send(aries.Reply("cate", map[string]string{
		"CC": strconv.Itoa(len(boardCategories)), "IC": strconv.Itoa(indexes),
		"VC": strconv.Itoa(variations), "R": strings.Join(list, ","),
	}))
}

// ranking answers snap with a header and one +snp per row. The disc asks for the top rows,
// for a friend list in BUDDIES, or for one player in FIND (0x4e0190).
func (l *lobby) ranking(ctx context.Context, p *player, f map[string]string) {
	number := func(key string) int { return atoiDefault(f[key], -1) }
	category, index, variation := number("CI"), number("II"), number("VI")
	if channel := number("CHAN"); channel < 6 || channel > 9 || number("SEQN") < 0 ||
		category < 0 || category >= len(boardCategories) ||
		index < 0 || index >= len(boardCategories[category].indexes) ||
		variation < 0 || variation >= len(boardCategories[category].indexes[index].variations) {
		l.env.Log.Info("ranking unknown", "channel", number("CHAN"),
			"category", category, "index", index, "variation", variation)
		p.client.Send(aries.Reply("snapfail", nil))
		return
	}
	board := boardCategories[category].indexes[index]
	key := board.variations[variation].key

	l.mu.Lock()
	self := p.persona
	l.mu.Unlock()
	var names []string
	request := "top"
	if find, ok := f["FIND"]; ok {
		request, names = "find", []string{find}
	} else if buddies, ok := f["BUDDIES"]; ok {
		request, names = "friends", strings.Split(buddies, ",")
	}
	var rows []storage.StatRow
	var err error
	if names != nil {
		rows, err = l.rankPlayers(ctx, self, names, board, key)
	} else {
		start, count := max(number("START"), 0), boardRows
		if n := number("RANGE"); n >= 0 {
			count = n
		}
		if count = min(count, boardRows-start); count > 0 {
			rows, err = l.topPlayers(ctx, board, key, start, count)
		}
	}
	if err != nil {
		l.storeFailure(p.client, "snap", err)
		return
	}
	l.env.Log.Info("ranking sent", "request", request, "category", category,
		"index", index, "variation", variation, "start", number("START"), "range", number("RANGE"), "rows", len(rows))

	reply := map[string]string{
		"CHAN": f["CHAN"], "SEQN": f["SEQN"], "RANGE": strconv.Itoa(len(rows)), "DESC": board.name,
		"CC": strconv.Itoa(len(board.columns) + 2), "FC": "2",
	}
	addColumn := func(i int, title, justify string, width int) {
		n := strconv.Itoa(i)
		reply["COLNAME"+n], reply["COLDESC"+n] = title, title
		reply["COLPARAM"+n], reply["COLWIDTH"+n] = justify, strconv.Itoa(width)
	}
	addColumn(0, "Rank", "l", 48)
	addColumn(1, "Name", "l", 140)
	for i, c := range board.columns {
		addColumn(i+2, c.title, "r", 80)
	}
	p.client.Send(aries.Reply("snap", reply))
	for _, row := range rows {
		p.client.Send(aries.Reply("+snp", l.rankingRow(row)))
	}
}

// rankingRow repeats rank and name in S because the disc shows only the columns in S.
func (l *lobby) rankingRow(row storage.StatRow) map[string]string {
	rank := strconv.FormatInt(row.Rank, 10)
	cells := []string{rank, row.Name}
	for _, v := range row.Extra {
		cells = append(cells, wholeNumber(v.Value))
	}
	l.mu.Lock()
	_, online := l.online[strings.ToLower(row.Name)]
	l.mu.Unlock()
	fields := map[string]string{"R": rank, "P": wholeNumber(row.Value), "O": "0", "N": row.Name, "S": strings.Join(cells, ",")}
	if online {
		fields["O"] = "1"
	}
	return fields
}

func (l *lobby) topPlayers(ctx context.Context, board boardIndex, key string, start, count int) ([]storage.StatRow, error) {
	if l.stats == nil {
		return nil, errNoStats
	}
	return l.stats.TopStats(ctx, gameKey, key, start+1, count, board.keys())
}

// rankPlayers returns the named players with their place among everyone, best first.
// A "$" is the player who asks. Players without a saved match are left out.
func (l *lobby) rankPlayers(ctx context.Context, self string, names []string, board boardIndex, key string) ([]storage.StatRow, error) {
	finder, ok := l.env.Store.(personaFinder)
	if !ok || l.stats == nil {
		return nil, errNoStats
	}
	var rows []storage.StatRow
	seen := make(map[int64]bool)
	for _, name := range names[:min(len(names), maxBuddies)] {
		if name == "$" {
			name = self
		}
		if name == "" {
			continue
		}
		persona, found, err := finder.PersonaByName(ctx, name)
		if err != nil {
			return nil, err
		}
		if !found || seen[persona.ID] {
			continue
		}
		seen[persona.ID] = true
		_, values, err := l.stats.PersonaStats(ctx, gameKey, persona.ID, append([]string{key}, board.keys()...))
		if err != nil {
			return nil, err
		}
		if len(values) == 0 || values[0].Rank == 0 {
			continue
		}
		rows = append(rows, storage.StatRow{PersonaID: persona.ID, Name: persona.Name, StatValue: values[0], Extra: values[1:]})
	}
	slices.SortStableFunc(rows, func(a, b storage.StatRow) int { return cmp.Compare(a.Rank, b.Rank) })
	return rows, nil
}

// worldRank is the place by World Challenge Rep, or 0 without one. The user reply has it as RANK (0x4e46d0).
func (l *lobby) worldRank(ctx context.Context, persona int64) string {
	if l.stats == nil {
		return "0"
	}
	_, values, err := l.stats.PersonaStats(ctx, gameKey, persona, []string{repKey})
	if err != nil || len(values) == 0 {
		return "0"
	}
	return strconv.FormatInt(values[0].Rank, 10)
}

func (b boardIndex) keys() []string {
	keys := make([]string, len(b.columns))
	for i, c := range b.columns {
		keys[i] = c.key
	}
	return keys
}

// wholeNumber drops the decimals of a stored stat.
func wholeNumber(value string) string {
	whole, _, _ := strings.Cut(value, ".")
	return whole
}
