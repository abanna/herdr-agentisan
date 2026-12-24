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
	// InHerdr is true when HERDR_ENV=1.
	InHerdr bool
	// SocketPath and BinPath are how the plugin talks back to herdr.
	SocketPath string
	BinPath    string
	// PluginID, Root, ConfigDir and StateDir describe the plugin itself.
	// Root is a managed checkout that may be replaced: keep config in
	// ConfigDir and runtime state in StateDir, never in Root.
	PluginID  string
	Root      string
	ConfigDir string
	StateDir  string
	// ActionID is set for manifest actions; EventName for startup and event
	// hooks.
	ActionID  string
	EventName string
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
		InHerdr:    get("HERDR_ENV") == "1",
		SocketPath: get("HERDR_SOCKET_PATH"),
		BinPath:    get("HERDR_BIN_PATH"),
		PluginID:   get("HERDR_PLUGIN_ID"),
		Root:       get("HERDR_PLUGIN_ROOT"),
		ConfigDir:  get("HERDR_PLUGIN_CONFIG_DIR"),
		StateDir:   get("HERDR_PLUGIN_STATE_DIR"),
		ActionID:   get("HERDR_PLUGIN_ACTION_ID"),
		EventName:  get("HERDR_PLUGIN_EVENT"),
	}
}
