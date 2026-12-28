package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/app"
)

func TestDefaultGamesRunEveryTitle(t *testing.T) {
	conf, err := app.FromEnv(func(string) string { return "" })
	require.NoError(t, err)
	enabled := strings.Split(conf.Games, ",")
	for _, d := range definitions(conf) {
		if slices.Contains(app.OptInGames, d.Info.Key) {
			require.NotContains(t, enabled, d.Info.Key, "opt-in title in the default REI_NATION_GAMES")
			continue
		}
		require.Contains(t, enabled, d.Info.Key, "registered title missing from the default REI_NATION_GAMES")
	}
	require.Len(t, enabled, len(definitions(conf))-len(app.OptInGames), "default REI_NATION_GAMES names an unregistered title")
}
