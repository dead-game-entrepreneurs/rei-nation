package app_test

import (
	"log/slog"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/app"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/game"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/games/gera"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/games/nascar04"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/games/tsbo"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/demangler"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"
)

func TestSelect(t *testing.T) {
	address := netip.MustParseAddr("127.0.0.1")
	conf := app.Config{Games: "nascar04", Bind: address, PublicIP: address, HealthPort: 8086}
	g := nascar04.Definition()
	got, err := conf.Select([]title.Definition{g})
	require.NoError(t, err)
	require.Len(t, got, 1)
	for _, titles := range []string{"", "typo", "nascar04,nascar04", "nascar04,"} {
		invalid := conf
		invalid.Games = titles
		_, err := invalid.Select([]title.Definition{g})
		require.Error(t, err, "accepted title list %q", titles)
	}
	conf.HealthPort = g.Info.TCPPort
	_, err = conf.Select([]title.Definition{g})
	require.Error(t, err, "accepted overlapping health and game ports")
}

func TestSelectSharesDemanglerPort(t *testing.T) {
	address := netip.MustParseAddr("127.0.0.1")
	conf := app.Config{Games: "nascar04,gera,tsbo,peer", Bind: address, PublicIP: address, HealthPort: 8086}
	// A second ProtoMangle title must not collide with NASCAR on port 3658.
	peer := title.Definition{Info: game.Info{Key: "peer", TCPPort: 20000}, Services: title.Services{Demangler: true},
		New: func(title.Env) title.Runtime { return nil }}
	registry := []title.Definition{nascar04.Definition(), gera.Definition(false), tsbo.Definition(), peer}
	got, err := conf.Select(registry)
	require.NoError(t, err)
	require.Len(t, got, 4)
	for name, change := range map[string]func(*title.Definition){
		"second UDP claim": func(d *title.Definition) { d.Services.DemanglerOther = true },
		"own TCP 3658":     func(d *title.Definition) { d.Info.AuxTCP = []uint16{demangler.Port} },
		"own UDP 3658":     func(d *title.Definition) { d.Info.UDP = []uint16{demangler.Port} },
	} {
		invalid, pair := peer, conf
		change(&invalid)
		pair.Games = "nascar04,peer"
		_, err := pair.Select([]title.Definition{nascar04.Definition(), invalid})
		require.ErrorContains(t, err, "demangler", name)
	}
	conf.Games, conf.HealthPort = "nascar04", demangler.Port
	_, err = conf.Select(registry)
	require.Error(t, err, "accepted health port on the demangler port")
}

func TestFromEnv(t *testing.T) {
	env := map[string]string{"REI_NATION_BIND": "192.0.2.5", "REI_NATION_GERA_RELAY_FORCE": "Ace,Bond"}
	conf, err := app.FromEnv(func(k string) string { return env[k] })
	require.NoError(t, err)
	require.Equal(t, netip.MustParseAddr("192.0.2.5"), conf.PublicIP, "public IP defaults to the bind address")
	require.Equal(t, uint16(8086), conf.HealthPort)
	require.Equal(t, "nascar04,gera,tsfp,tsbo,nbastreetv3", conf.Games)
	require.Equal(t, []string{"Ace", "Bond"}, conf.RelayForce)
	require.Nil(t, conf.SendRecoveryMail, "recovery mail stays off without SMTP settings")

	env["REI_NATION_HEALTH_PORT"] = "0"
	_, err = app.FromEnv(func(k string) string { return env[k] })
	require.Error(t, err)
	_, err = app.HealthPort(func(k string) string { return env[k] })
	require.Error(t, err)
}

func TestDatabaseURL(t *testing.T) {
	_, err := app.DatabaseURL(func(string) string { return "" })
	require.Error(t, err)
	env := map[string]string{"POSTGRES_PASSWORD": "synthetic", "REI_NATION_PG_PORT": "55488"}
	dsn, err := app.DatabaseURL(func(k string) string { return env[k] })
	require.NoError(t, err)
	require.Equal(t, "postgres://eanation:synthetic@127.0.0.1:55488/eanation?sslmode=disable", dsn)
	env["REI_NATION_DATABASE_URL"] = "postgres://db.invalid/eanation"
	dsn, err = app.DatabaseURL(func(k string) string { return env[k] })
	require.NoError(t, err)
	require.Equal(t, "postgres://db.invalid/eanation", dsn)

	// An external URL that names its role but no password takes POSTGRES_PASSWORD.
	env["POSTGRES_PASSWORD"] = "syn/th:etic@"
	env["REI_NATION_DATABASE_URL"] = "postgres://eanation@127.0.0.1:55430/eanation?sslmode=disable"
	dsn, err = app.DatabaseURL(func(k string) string { return env[k] })
	require.NoError(t, err)
	require.Equal(t, "postgres://eanation:syn%2Fth%3Aetic%40@127.0.0.1:55430/eanation?sslmode=disable", dsn)
	env["REI_NATION_DATABASE_URL"] = "postgres://eanation:inline@127.0.0.1:55430/eanation"
	dsn, err = app.DatabaseURL(func(k string) string { return env[k] })
	require.NoError(t, err)
	require.Equal(t, "postgres://eanation:inline@127.0.0.1:55430/eanation", dsn)
}

func TestLogLevel(t *testing.T) {
	for value, want := range map[string]slog.Level{"": slog.LevelInfo, "debug": slog.LevelDebug, "INFO": slog.LevelInfo,
		"warn": slog.LevelWarn, "error": slog.LevelError} {
		level, err := app.LogLevel(func(string) string { return value })
		require.NoError(t, err, value)
		require.Equal(t, want, level, value)
	}
	_, err := app.LogLevel(func(string) string { return "verbose" })
	require.ErrorContains(t, err, "REI_NATION_LOG_LEVEL")
}
