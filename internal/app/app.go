// Package app reads and validates the REI_NATION_* configuration and selects
// the titles to run. internal/server binds and runs them.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/games/bf2142"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/server"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/demangler"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/title"
)

type Config struct {
	Games            string
	Bind             netip.Addr
	PublicIP         netip.Addr
	HealthPort       uint16
	Relay            string
	RelayDir         string
	RelayForce       []string
	SendRecoveryMail func(ctx context.Context, recipient, subject, body string) error
	TSFP             TSFP
	BF2142           bf2142.Config
}

// TSFP holds the TimeSplitters FESL certificate and optional relay settings.
type TSFP struct {
	CertFile, KeyFile, RelayIP               string
	RelayTokens, RelayCertFile, RelayKeyFile string
}

// defaultGames runs every registered title but OptInGames when
// REI_NATION_GAMES is unset.
const defaultGames = "nascar04,gera,tsfp,tsbo,nbastreetv3"

// OptInGames need operator files (bf2142: a certificate and renwspy's link
// token), so they run only when REI_NATION_GAMES lists them.
var OptInGames = []string{"bf2142"}

func lookup(getenv func(string) string) func(key, fallback string) string {
	return func(key, fallback string) string {
		if value := getenv(key); value != "" {
			return value
		}
		return fallback
	}
}

// LogLevel is REI_NATION_LOG_LEVEL: debug, info (the default), warn or error.
// See docs/logging.md for what each level records.
func LogLevel(getenv func(string) string) (slog.Level, error) {
	switch level := lookup(getenv)("REI_NATION_LOG_LEVEL", "info"); strings.ToLower(level) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("REI_NATION_LOG_LEVEL must be debug, info, warn or error, not %q", level)
	}
}

// HealthPort is REI_NATION_HEALTH_PORT, also read alone by the -healthcheck probe.
func HealthPort(getenv func(string) string) (uint16, error) {
	port, err := strconv.ParseUint(lookup(getenv)("REI_NATION_HEALTH_PORT", "8086"), 10, 16)
	if err != nil || port == 0 {
		return 0, errors.New("invalid REI_NATION_HEALTH_PORT")
	}
	return uint16(port), nil
}

// FromEnv reads the configuration. getenv is os.Getenv outside tests.
func FromEnv(getenv func(string) string) (Config, error) {
	env := lookup(getenv)
	var c Config
	var err error
	if c.HealthPort, err = HealthPort(getenv); err != nil {
		return c, err
	}
	if c.Bind, err = netip.ParseAddr(env("REI_NATION_BIND", "127.0.0.1")); err != nil {
		return c, errors.New("invalid REI_NATION_BIND")
	}
	if c.PublicIP, err = netip.ParseAddr(env("REI_NATION_PUBLIC_IP", c.Bind.String())); err != nil {
		return c, errors.New("invalid REI_NATION_PUBLIC_IP")
	}
	c.Games, c.Relay, c.RelayDir = env("REI_NATION_GAMES", defaultGames), env("REI_NATION_RELAY", "auto"), getenv("REI_NATION_GERA_RELAY_DIR")
	if force := getenv("REI_NATION_GERA_RELAY_FORCE"); force != "" {
		c.RelayForce = strings.Split(force, ",")
	}
	c.SendRecoveryMail, err = NewRecoverySender(getenv("REI_NATION_SMTP_ADDR"), getenv("REI_NATION_SMTP_FROM"),
		getenv("REI_NATION_SMTP_USER"), getenv("REI_NATION_SMTP_PASSWORD"))
	if err != nil {
		return c, err
	}
	c.TSFP = TSFP{
		CertFile: env("REI_NATION_TSFP_CERT", "/tsfp-certs/fesl-cert.pem"), KeyFile: env("REI_NATION_TSFP_KEY", "/tsfp-certs/fesl-key.pem"),
		RelayIP: getenv("REI_NATION_TSFP_RELAY_IP"), RelayTokens: getenv("REI_NATION_TSFP_RELAY_TOKENS"),
		RelayCertFile: getenv("REI_NATION_TSFP_RELAY_CONTROL_CERT"), RelayKeyFile: getenv("REI_NATION_TSFP_RELAY_CONTROL_KEY"),
	}
	if c.BF2142, err = bf2142FromEnv(getenv); err != nil {
		return c, err
	}
	return c, nil
}

// DatabaseURL is REI_NATION_DATABASE_URL, or a loopback URL built from
// POSTGRES_PASSWORD and REI_NATION_PG_PORT. POSTGRES_PASSWORD also fills an
// external URL that names no password, so the secret stays out of the URL.
func DatabaseURL(getenv func(string) string) (string, error) {
	password := getenv("POSTGRES_PASSWORD")
	if dsn := getenv("REI_NATION_DATABASE_URL"); dsn != "" {
		u, err := url.Parse(dsn)
		if err != nil || u.User == nil || password == "" || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
			return dsn, nil
		}
		if _, set := u.User.Password(); set {
			return dsn, nil
		}
		u.User = url.UserPassword(u.User.Username(), password)
		return u.String(), nil
	}
	if password == "" {
		return "", errors.New("set REI_NATION_DATABASE_URL or POSTGRES_PASSWORD")
	}
	u := url.URL{
		Scheme: "postgres", User: url.UserPassword("eanation", password), Path: "/eanation",
		Host: net.JoinHostPort("127.0.0.1", lookup(getenv)("REI_NATION_PG_PORT", "55434")), RawQuery: "sslmode=disable",
	}
	return u.String(), nil
}

// Select returns the registered titles named in Games, in order, refusing
// overlapping ports except the demangler port its users share.
func (c Config) Select(registry []title.Definition) ([]title.Definition, error) {
	if !c.Bind.Is4() || !c.PublicIP.Is4() || c.PublicIP.IsUnspecified() ||
		c.PublicIP.IsMulticast() || c.PublicIP == netip.MustParseAddr("255.255.255.255") || c.HealthPort == 0 {
		return nil, errors.New("bind and advertised addresses must be IPv4, public IP must be reachable, and health port must be set")
	}
	definitions := make(map[string]title.Definition, len(registry))
	for _, d := range registry {
		if _, exists := definitions[d.Info.Key]; exists {
			return nil, fmt.Errorf("duplicate title registration %q", d.Info.Key)
		}
		definitions[d.Info.Key] = d
	}
	used := map[uint16]string{c.HealthPort: "health"}
	usedUDP := make(map[uint16]string)
	if c.Relay != "" && c.Relay != "auto" && c.Relay != "always" && c.Relay != "off" {
		return nil, errors.New("REI_NATION_RELAY must be auto, always, or off")
	}
	var selected []title.Definition
	for key := range strings.SplitSeq(c.Games, ",") {
		key = strings.TrimSpace(key)
		d, ok := definitions[key]
		if !ok || d.Info.TCPPort == 0 || d.New == nil {
			return nil, fmt.Errorf("unknown or invalid title %q", key)
		}
		for _, ep := range []struct {
			protocol string
			ports    []uint16
			used     map[uint16]string
		}{
			{"TCP", d.Info.Ports(), used},
			{"UDP", d.Info.UDP, usedUDP},
		} {
			for _, port := range ep.ports {
				if prior, ok := ep.used[port]; ok {
					return nil, fmt.Errorf("%s port %d is shared by %s and %s", ep.protocol, port, prior, key)
				}
				if port == 0 {
					return nil, fmt.Errorf("invalid %s port for %s", ep.protocol, key)
				}
				ep.used[port] = key
			}
		}
		selected = append(selected, d)
	}
	other := ""
	for _, d := range selected {
		if !d.Services.UsesDemangler() {
			continue
		}
		for _, ep := range []struct {
			protocol string
			used     map[uint16]string
		}{{"TCP", used}, {"UDP", usedUDP}} {
			if prior, ok := ep.used[demangler.Port]; ok {
				return nil, fmt.Errorf("%s port %d is shared by %s and the demangler", ep.protocol, demangler.Port, prior)
			}
		}
		if d.Services.DemanglerOther {
			if other != "" {
				return nil, fmt.Errorf("%s and %s both claim demangler UDP traffic", other, d.Info.Key)
			}
			other = d.Info.Key
		}
	}
	return selected, nil
}

// Validate runs each selected title's own settings check.
func (c Config) Validate(selected []title.Definition) error {
	for _, d := range selected {
		if d.Validate != nil {
			if err := d.Validate(c.PublicIP); err != nil {
				return err
			}
		}
	}
	return nil
}

// Run hands the configuration and selected titles to the server.
func Run(ctx context.Context, c Config, selected []title.Definition, store server.Store, log *slog.Logger) error {
	return server.Run(ctx, server.Options{Bind: c.Bind, PublicIP: c.PublicIP, HealthPort: c.HealthPort,
		Env: title.Env{Relay: c.Relay, RelayDir: c.RelayDir, RelayForce: c.RelayForce, SendRecoveryMail: c.SendRecoveryMail}},
		selected, store, log)
}

// bf2142FromEnv reads the REI_NATION_BF2142_* settings.
func bf2142FromEnv(getenv func(string) string) (bf2142.Config, error) {
	env := lookup(getenv)
	c := bf2142.Config{
		CertFile: env("REI_NATION_BF2142_CERT", "/bf2142-certs/fesl-cert.pem"), KeyFile: env("REI_NATION_BF2142_KEY", "/bf2142-certs/fesl-key.pem"),
		StrCryptKey: getenv("REI_NATION_BF2142_STRCRYPT_KEY"), TOS: getenv("REI_NATION_BF2142_TOS"),
		MessagingHost: getenv("REI_NATION_BF2142_MESSAGING_HOST"), TheaterHost: getenv("REI_NATION_BF2142_THEATER_HOST"),
		RenwspyURL: env("REI_NATION_BF2142_RENWSPY_URL", "http://127.0.0.1:18120"), LinkTokenFile: env("REI_NATION_BF2142_LINK_TOKEN_FILE", "/bf2142-certs/link-token"),
	}
	switch tlsOn := strings.ToLower(env("REI_NATION_BF2142_TLS", "false")); tlsOn {
	case "true", "1":
		c.TLS = true
	case "false", "0":
	default:
		return c, fmt.Errorf("REI_NATION_BF2142_TLS must be true or false, not %q", tlsOn)
	}
	for key, port := range map[string]*int{"REI_NATION_BF2142_MESSAGING_PORT": &c.MessagingPort, "REI_NATION_BF2142_THEATER_PORT": &c.TheaterPort} {
		if v := getenv(key); v != "" {
			n, err := strconv.ParseUint(v, 10, 16)
			if err != nil {
				return c, fmt.Errorf("invalid %s", key)
			}
			*port = int(n)
		}
	}
	return c, nil
}
