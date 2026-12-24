// Package plugin is the plugin's domain: what herdr hands a plugin process
// (its runtime environment and manifest) and what the plugin does with it.
//
// Commands in internal/cli parse and render; the rules live here, so an
// action, an event hook and a test all see the same behaviour.
package plugin

// Env is the runtime environment herdr injects into every plugin process.
// Outside herdr every field is empty; that is not an error, because the
// binary can also be run by hand.
type Env struct {
	SocketPath string
	// Keep config in ConfigDir and runtime state in StateDir. Herdr can replace the checkout.
	ConfigDir string
	StateDir  string
	ActionID  string
}

// EnvFrom reads the runtime environment through lookup (os.LookupEnv in
// production). Taking the lookup rather than reading the process environment
// keeps tests from ever seeing a developer's live herdr variables.
func EnvFrom(lookup func(string) (string, bool)) Env {
	get := func(k string) string {
		v, _ := lookup(k)
		return v
	}
	return Env{
		SocketPath: get("HERDR_SOCKET_PATH"),
		ConfigDir:  get("HERDR_PLUGIN_CONFIG_DIR"),
		StateDir:   get("HERDR_PLUGIN_STATE_DIR"),
		ActionID:   get("HERDR_PLUGIN_ACTION_ID"),
	}
}
