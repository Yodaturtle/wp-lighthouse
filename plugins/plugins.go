// Package plugins holds the WordPress plugins that ship with Lighthouse: the connector that
// links a site to Lighthouse and the plugin that restores a backup without Lighthouse.
package plugins

import "embed"

// Files are the folders of both plugins as they are installed in WordPress.
//
//go:embed all:lighthouse-connector all:lighthouse-restore
var Files embed.FS
