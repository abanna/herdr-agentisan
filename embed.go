// Package agentisan carries the plugin folder inside the program, so that one downloaded file installs it.
package agentisan

import "embed"

// Files are what herdr and a spawned worker read from the plugin folder, beside bin/.
//
//go:embed herdr-plugin.toml all:claude-plugin roles
var Files embed.FS
