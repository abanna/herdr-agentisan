package config_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/config"
)

// TestDotenvGivesTheConfigurationAndNothingElse: a command runs in whatever
// folder its caller is in, so ./.env is often some project's own. It gives
// Load's settings their values and puts nothing in the process's environment,
// where it would choose the plugin's directories, a worker's id or gh's token.
// Not parallel: Load reads process environment and the working directory.
func TestDotenvGivesTheConfigurationAndNothingElse(t *testing.T) {
	settings := map[string]string{
		"HERDR_AGENTISAN_ENV": "staging", "HERDR_AGENTISAN_LOG_LEVEL": "debug", "HERDR_AGENTISAN_LOG_FORMAT": "json",
		"HERDR_AGENTISAN_SERVICE_NAME": "canary", "HERDR_AGENTISAN_OTLP_ENDPOINT": "localhost:4318",
		"HERDR_AGENTISAN_TRACE_SAMPLE_RATIO": "0.25", "HERDR_AGENTISAN_DAEMON_LOCK_WAIT": "30s", "HERDR_AGENTISAN_ALLOW_UNVERIFIED": "true",
	}
	others := map[string]string{
		"HERDR_PLUGIN_CONFIG_DIR": "/repo/config", "HERDR_PLUGIN_STATE_DIR": "/repo/state", "XDG_STATE_HOME": "/repo/xdg",
		"HERDR_AGENTISAN_WORKER": "ha-coder-1", "GH_TOKEN": "x", "GITHUB_TOKEN": "y",
		"OTEL_EXPORTER_OTLP_HEADERS": "x-example=value", "PROJECT_SECRET": "fixture",
	}
	var dotenv string
	for _, vars := range []map[string]string{settings, others} {
		for name, value := range vars {
			t.Setenv(name, "") // so the cleanup restores what the test found
			require.NoError(t, os.Unsetenv(name))
			dotenv += name + "=" + value + "\n"
		}
	}
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".env"), []byte(dotenv), 0o600))
	t.Chdir(dir)

	cfg, err := config.Load()
	require.NoError(t, err)

	assert.Equal(t, config.Config{
		Env: "staging", LogLevel: "debug", LogFormat: "json", ServiceName: "canary", OTLPEndpoint: "localhost:4318",
		TraceSampleRatio: 0.25, DaemonLockWait: 30 * time.Second, AllowUnverified: true,
	}, cfg, "every setting can come from .env")
	for _, vars := range []map[string]string{settings, others} {
		for name := range vars {
			t.Run(name, func(t *testing.T) {
				_, set := os.LookupEnv(name)
				assert.False(t, set, "%s came from the folder's .env", name)
			})
		}
	}
}
