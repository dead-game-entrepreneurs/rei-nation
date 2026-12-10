package presence_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/presence"
)

func TestElsewhereReturnsNewestOtherTitle(t *testing.T) {
	hub := presence.New()
	_, ok := hub.Elsewhere("gera", "Bond")
	require.False(t, ok)

	hub.Set("gera", "Bond", map[string]string{"SHOW": "CHAT"})
	_, ok = hub.Elsewhere("gera", "bond")
	require.False(t, ok, "a title never sees its own status as elsewhere")
	got, ok := hub.Elsewhere("tsfp", "BOND")
	require.True(t, ok, "persona names match without case")
	require.Equal(t, "gera", got.Title)
	require.Equal(t, "Bond", got.Persona)

	hub.Set("nascar04", "Bond", map[string]string{"SHOW": "AWAY"})
	got, _ = hub.Elsewhere("tsfp", "Bond")
	require.Equal(t, "nascar04", got.Title, "the newest status wins")
	got.Fields["SHOW"] = "changed"
	again, _ := hub.Elsewhere("tsfp", "Bond")
	require.Equal(t, "AWAY", again.Fields["SHOW"], "callers get a copy")

	hub.Set("nascar04", "Bond", nil)
	got, _ = hub.Elsewhere("tsfp", "Bond")
	require.Equal(t, "gera", got.Title, "going offline in one title leaves the other")
	hub.Set("gera", "Bond", nil)
	_, ok = hub.Elsewhere("tsfp", "Bond")
	require.False(t, ok)
}

func TestWatchSeesOtherTitlesInOrder(t *testing.T) {
	hub := presence.New()
	var mu sync.Mutex
	var seen []string
	stop := hub.Watch("gera", func(persona string) {
		mu.Lock()
		seen = append(seen, persona)
		mu.Unlock()
	})
	hub.Set("gera", "Bond", map[string]string{"SHOW": "CHAT"}) // own title: not delivered
	hub.Set("tsfp", "Oddjob", map[string]string{"SHOW": "CHAT"})
	hub.Set("tsfp", "Oddjob", map[string]string{"SHOW": "CHAT"}) // unchanged: not delivered
	hub.Set("nascar04", "Xenia", map[string]string{"SHOW": "CHAT"})
	hub.Set("tsfp", "Ghost", nil) // never online: not delivered
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(seen) == 2
	}, time.Second, 5*time.Millisecond)
	stop()
	stop()
	hub.Set("tsfp", "Oddjob", nil)
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{"Oddjob", "Xenia"}, seen, "nothing arrives after stop")
}

// A watcher may take its own locks while titles publish under theirs.
func TestWatchNeverRunsInsideSet(t *testing.T) {
	hub := presence.New()
	var title sync.Mutex
	got := make(chan string, 1)
	stop := hub.Watch("nascar04", func(persona string) {
		title.Lock()
		defer title.Unlock()
		got <- persona
	})
	defer stop()
	title.Lock()
	hub.Set("gera", "Bond", map[string]string{"SHOW": "CHAT"})
	title.Unlock()
	select {
	case persona := <-got:
		require.Equal(t, "Bond", persona)
	case <-time.After(time.Second):
		require.FailNow(t, "watcher was not called")
	}
}

func TestNilHubKeepsPresenceLocal(t *testing.T) {
	var hub *presence.Hub
	hub.Set("gera", "Bond", map[string]string{"SHOW": "CHAT"})
	_, ok := hub.Elsewhere("tsfp", "Bond")
	require.False(t, ok)
	hub.Watch("gera", func(string) { require.Fail(t, "nil hub called a watcher") })()
}

func TestSessionFieldsStayInTheirTitle(t *testing.T) {
	hub := presence.New()
	hub.Set("gera", "Bond", map[string]string{"SHOW": "CHAT", "STAT": "Lobby", "PROD": "GoldenEye", "TITL": "GERA",
		"ATTR": "x", "SESS": "game-7", "TIID": "9", "EXTR": "join"})
	got, ok := hub.Elsewhere("tsfp", "Bond")
	require.True(t, ok)
	require.Equal(t, map[string]string{"SHOW": "CHAT", "STAT": "Lobby", "PROD": "GoldenEye", "TITL": "GERA"}, got.Fields)
}

// Follow registers before its Runner starts, and its context ends with the Runner.
func TestFollowRegistersAtOnceAndCancelsOnStop(t *testing.T) {
	hub := presence.New()
	got := make(chan context.Context, 1)
	run := hub.Follow("gera", func(ctx context.Context, persona string) { got <- ctx })
	hub.Set("tsfp", "Bond", map[string]string{"SHOW": "CHAT"})
	var ctx context.Context
	select {
	case ctx = <-got:
	case <-time.After(time.Second):
		require.FailNow(t, "change before the Runner started was lost")
	}
	require.NoError(t, ctx.Err())
	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(runCtx) }()
	cancel()
	require.NoError(t, <-done)
	require.Error(t, ctx.Err(), "callback context ends with the Runner")
}
