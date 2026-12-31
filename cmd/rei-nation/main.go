package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/app"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/games/bf2142"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/games/gera"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/games/nascar04"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/games/nbastreetv3"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/games/tsbo"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/games/tsfp"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/storage"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"
)

func main() {
	health := flag.Bool("healthcheck", false, "check the local readiness endpoint")
	flag.Parse()
	var dest io.Writer = os.Stderr
	// REI_NATION_LOG_FILE also appends logs to a file; piping stderr on Windows mangles it.
	var logFileErr error
	if path := os.Getenv("REI_NATION_LOG_FILE"); path != "" && !*health {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err == nil {
			defer f.Close()
			dest = io.MultiWriter(os.Stderr, f)
		}
		logFileErr = err
	}
	level, levelErr := app.LogLevel(os.Getenv)
	log := slog.New(slog.NewJSONHandler(dest, &slog.HandlerOptions{Level: level}))
	if levelErr != nil {
		log.Error("Rei Nation stopped", "error", levelErr)
		os.Exit(1)
	}
	if logFileErr != nil {
		log.Warn("REI_NATION_LOG_FILE not opened; logging to stderr only", "error", logFileErr)
	}
	if err := run(*health, log); err != nil {
		log.Error("Rei Nation stopped", "error", err)
		os.Exit(1)
	}
}

func run(health bool, log *slog.Logger) error {
	if health {
		port, err := app.HealthPort(os.Getenv)
		if err != nil {
			return err
		}
		client := http.Client{Timeout: 2 * time.Second}
		res, err := client.Get("http://127.0.0.1:" + strconv.Itoa(int(port)) + "/healthz")
		if err != nil {
			return err
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return errors.New("server unhealthy: " + res.Status)
		}
		return nil
	}
	conf, err := app.FromEnv(os.Getenv)
	if err != nil {
		return err
	}
	selected, err := conf.Select(definitions(conf))
	if err != nil {
		return err
	}
	if err := conf.Validate(selected); err != nil {
		return err
	}
	dsn, err := app.DatabaseURL(os.Getenv)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	initCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	db, err := storage.Open(initCtx, dsn)
	cancel()
	if err != nil {
		return err
	}
	defer db.Close()
	return app.Run(ctx, conf, selected, db, log)
}

// definitions registers every title. REI_NATION_GAMES chooses among them.
func definitions(conf app.Config) []title.Definition {
	return []title.Definition{
		nascar04.Definition(),
		gera.Definition(conf.RelayDir != ""),
		tsfp.Definition(conf.TSFP.CertFile, conf.TSFP.KeyFile, conf.TSFP.RelayIP, tsfp.RemoteRelayConfig{
			TokensFile: conf.TSFP.RelayTokens, CertFile: conf.TSFP.RelayCertFile, KeyFile: conf.TSFP.RelayKeyFile,
		}),
		tsbo.Definition(),
		nbastreetv3.Definition(),
		bf2142.Definition(conf.BF2142),
	}
}
