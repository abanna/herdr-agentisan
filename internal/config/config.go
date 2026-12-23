// Package config loads runtime configuration from the environment.
//
// Precedence is flags > environment > .env file > defaults. No secret carries
// a default: when one is added, Load must return an error rather than silently
// fall back, so a missing credential fails at startup instead of at first use.
package config

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/joho/godotenv"
	"github.com/spf13/viper"
)

// EnvPrefix namespaces every environment variable this service reads.
const EnvPrefix = "HERDR_AGENTISAN"

// dotenvFile is the optional developer file Load reads from the working
// directory.
const dotenvFile = ".env"

// Config is the fully resolved runtime configuration.
type Config struct {
	// Env is the deployment environment: development, staging or production.
	Env string `mapstructure:"env"`
	// LogLevel is a zerolog level name: trace, debug, info, warn, error.
	LogLevel string `mapstructure:"log_level"`
	// LogFormat is "json" for machine-readable output or "console" for local use.
	LogFormat string `mapstructure:"log_format"`

	// ServiceName labels traces.
	ServiceName string `mapstructure:"service_name"`
	// OTLPEndpoint is the host:port of the OTLP/HTTP collector. Empty disables
	// span export, which is what a plain `go run` on a laptop wants.
	OTLPEndpoint string `mapstructure:"otlp_endpoint"`
	// TraceSampleRatio is the head-sampling ratio in [0,1].
	TraceSampleRatio float64 `mapstructure:"trace_sample_ratio"`

	// DaemonLockWait is how long a new daemon waits for the lock while it is
	// held by a daemon bound to a herdr socket that has since been replaced, as
	// during a live handoff (ADR-001 A3). More than zero, at most five minutes.
	DaemonLockWait time.Duration `mapstructure:"daemon_lock_wait"`
	// AllowUnverified lets the daemon run against a herdr protocol version
	// this build has not been verified against, after a herdr update and
	// until the pin is bumped (ADR-001 A4).
	AllowUnverified bool `mapstructure:"allow_unverified"`
}

// MaxDaemonLockWait caps DaemonLockWait: a wait that long means the old daemon
// is wedged, and waiting longer only delays the error that says so.
const MaxDaemonLockWait = 5 * time.Minute

type configKey struct{}

// Into returns a context carrying cfg, so commands read the configuration main
// loaded instead of the environment again.
func Into(ctx context.Context, cfg Config) context.Context {
	return context.WithValue(ctx, configKey{}, cfg)
}

// From returns the configuration Into stored, and whether there was one.
func From(ctx context.Context) (Config, bool) {
	cfg, ok := ctx.Value(configKey{}).(Config)
	return cfg, ok
}

// Load resolves configuration from .env (if present), the environment and
// defaults, then validates it.
func Load() (Config, error) {
	// A missing .env is not an error: most environments inject real
	// variables and never ship the file. Anything but a regular file is
	// skipped before godotenv opens it — opening a FIFO blocks until a writer
	// appears, which would hang startup on a developer convenience. Stat
	// follows symlinks, so a link to a regular file still loads.
	var dotenv map[string]string
	if info, err := os.Stat(dotenvFile); err == nil && info.Mode().IsRegular() {
		dotenv, _ = godotenv.Read(dotenvFile)
	}

	v := viper.New()
	v.SetEnvPrefix(EnvPrefix)
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	v.SetDefault("env", "development")
	v.SetDefault("log_level", "info")
	v.SetDefault("log_format", "console")
	v.SetDefault("service_name", "herdr-agentisan")
	v.SetDefault("otlp_endpoint", "")
	v.SetDefault("trace_sample_ratio", 1.0)
	v.SetDefault("daemon_lock_wait", "15s")
	v.SetDefault("allow_unverified", false)

	// The file gives these keys a default and never enters the environment:
	// commands run in project folders, whose .env would choose the plugin's
	// directories. A variable that is set, even empty, wins over it.
	for _, key := range v.AllKeys() {
		name := EnvPrefix + "_" + strings.ToUpper(key)
		if _, set := os.LookupEnv(name); !set && dotenv[name] != "" {
			v.SetDefault(key, dotenv[name])
		}
	}

	// AutomaticEnv only resolves keys viper already knows about, and
	// SetDefault is what registers them — so every key above must have a
	// default, even an empty one.
	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return Config{}, fmt.Errorf("decode config: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate checks invariants that must hold before the process starts.
func (c Config) Validate() error {
	switch c.Env {
	case "development", "staging", "production":
	default:
		return fmt.Errorf("invalid env %q: want development, staging or production", c.Env)
	}
	switch c.LogFormat {
	case "json", "console":
	default:
		return fmt.Errorf("invalid log_format %q: want json or console", c.LogFormat)
	}
	if c.ServiceName == "" {
		return errors.New("service_name must not be empty")
	}
	if c.TraceSampleRatio < 0 || c.TraceSampleRatio > 1 {
		return fmt.Errorf("invalid trace_sample_ratio %v: want a ratio in [0,1]", c.TraceSampleRatio)
	}
	if c.DaemonLockWait <= 0 || c.DaemonLockWait > MaxDaemonLockWait {
		return fmt.Errorf("invalid daemon_lock_wait %v: want more than 0 and at most %v", c.DaemonLockWait, MaxDaemonLockWait)
	}
	return nil
}
