// Package stats builds the public, read-only revival-stats/v1 document served
// at GET /api/v1/stats on the loopback health listener: per enabled title,
// player counts and its lobbies' settings, never names or addresses. Titles
// fill a Snapshot; see docs/stats-api.md and docs/services/stats.md.
package stats

import (
	"encoding/json"
	"log/slog"
	"math"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// Schema and Service identify the document (docs/stats-api.md#document).
	Schema  = "revival-stats/v1"
	Service = "rei-nation"
	// maxText and maxID are the schema's length limits.
	maxText = 128
	maxID   = 64
)

// Reporter is implemented by a title runtime that reports stats. Stats must
// take only the title's own locks and never call storage.
type Reporter interface {
	Stats(now time.Time) Snapshot
}

// Snapshot is one title's live state.
type Snapshot struct {
	// PlayersOnline counts live sessions, one per connected client;
	// PlayersInLobbies counts those of them in a room, lobby or match.
	PlayersOnline, PlayersInLobbies int
	Lobbies                         []Lobby
}

// Lobby is one room, hosted game or match. Zero values mean unknown: a zero
// MaxPlayers, an empty GameType or Map and a zero StartedAt encode as null.
type Lobby struct {
	// ID is opaque and stable for the lobby's lifetime, never derived from a name.
	ID         string
	Playing    bool
	Players    int
	MaxPlayers int
	GameType   string
	Map        string
	// Attributes values are strings, integers, floats or booleans.
	Attributes map[string]any
	StartedAt  time.Time
}

// Title is one enabled title in the document.
type Title struct {
	Slug, Name, Platform string
	// Reporter is nil for a title that reports nothing; it is still listed.
	Reporter Reporter
}

// Document is the revival-stats/v1 response.
type Document struct {
	Schema      string `json:"schema"`
	Service     string `json:"service"`
	GeneratedAt string `json:"generated_at"`
	Games       []Game `json:"games"`
}

// Game is one title's entry.
type Game struct {
	Slug             string      `json:"slug"`
	Name             string      `json:"name"`
	Platform         string      `json:"platform"`
	PlayersOnline    int         `json:"players_online"`
	PlayersInLobbies int         `json:"players_in_lobbies"`
	Lobbies          []LobbyJSON `json:"lobbies"`
}

// LobbyJSON is one lobby as encoded; nil pointers encode as null.
type LobbyJSON struct {
	ID         string         `json:"id"`
	State      string         `json:"state"`
	Players    int            `json:"players"`
	MaxPlayers *int           `json:"max_players"`
	GameType   *string        `json:"game_type"`
	Map        *string        `json:"map"`
	Attributes map[string]any `json:"attributes"`
	StartedAt  *string        `json:"started_at"`
}

// Build snapshots every title in order and returns the document.
func Build(titles []Title, now time.Time) Document {
	doc := Document{Schema: Schema, Service: Service, GeneratedAt: timestamp(now), Games: make([]Game, 0, len(titles))}
	for _, t := range titles {
		game := Game{Slug: t.Slug, Name: t.Name, Platform: t.Platform, Lobbies: []LobbyJSON{}}
		if t.Reporter != nil {
			snap := t.Reporter.Stats(now)
			game.PlayersOnline = max(snap.PlayersOnline, 0)
			game.PlayersInLobbies = min(max(snap.PlayersInLobbies, 0), game.PlayersOnline)
			for _, l := range snap.Lobbies {
				game.Lobbies = append(game.Lobbies, encode(l))
			}
		}
		doc.Games = append(doc.Games, game)
	}
	return doc
}

// Marshal builds and encodes the document.
func Marshal(titles []Title, now time.Time) ([]byte, error) {
	return json.Marshal(Build(titles, now))
}

// Handler serves the document. It logs only at debug: the website polls it.
func Handler(titles []Title, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := Marshal(titles, time.Now())
		if err != nil {
			log.Warn("stats document not built", "error", err)
			http.Error(w, "stats unavailable", http.StatusInternalServerError)
			return
		}
		log.Debug("stats document served", "bytes", len(body))
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(body)
	})
}

func encode(l Lobby) LobbyJSON {
	out := LobbyJSON{ID: truncate(l.ID, maxID), State: "waiting", Players: max(l.Players, 0),
		GameType: text(l.GameType), Map: text(l.Map), Attributes: attributes(l.Attributes)}
	if out.ID == "" {
		out.ID = "0"
	}
	if l.Playing {
		out.State = "playing"
		if !l.StartedAt.IsZero() {
			started := timestamp(l.StartedAt)
			out.StartedAt = &started
		}
	}
	if l.MaxPlayers > 0 {
		limit := l.MaxPlayers
		out.MaxPlayers = &limit
	}
	return out
}

var attributeKey = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// attributes keeps the schema's key pattern and scalar value types.
func attributes(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for key, value := range in {
		if !attributeKey.MatchString(key) {
			continue
		}
		switch v := value.(type) {
		case string:
			out[key] = truncate(v, maxText)
		case bool, int, int32, int64, uint16, uint32:
			out[key] = v
		case float64:
			if !math.IsNaN(v) && !math.IsInf(v, 0) {
				out[key] = v
			}
		}
	}
	return out
}

func text(s string) *string {
	s = truncate(strings.TrimSpace(s), maxText)
	if s == "" {
		return nil
	}
	return &s
}

// truncate keeps valid UTF-8 within limit characters.
func truncate(s string, limit int) string {
	s = strings.ToValidUTF8(s, "")
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	return string([]rune(s)[:limit])
}

func timestamp(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}
