// Package web embeds the FlagForge dashboard assets.
package web

import "embed"

// Files holds the static dashboard files.
//
//go:embed index.html app.js styles.css favicon.svg
var Files embed.FS
