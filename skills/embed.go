// Package skills holds the skills the plugin ships, embedded so the binary
// installs them without its checkout (#219).
package skills

import "embed"

// FS holds the herdr-workforce skill: its page and its two references.
//
//go:embed herdr-workforce/SKILL.md herdr-workforce/references/boss-loop.md herdr-workforce/references/messaging.md
var FS embed.FS
