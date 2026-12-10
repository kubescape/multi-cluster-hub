// Package ui holds the hub's web UI.
package ui

import "embed"

//go:embed index.html css js
var Files embed.FS
