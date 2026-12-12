// Package webui embeds the compiled user interface.
package webui

import "embed"

// Dist contains the build output of the web application.
//
//go:embed all:dist
var Dist embed.FS
