//go:build arcbrowser

package core

import (
	"embed"
	"io/fs"
)

//go:embed browser_dist/browser.html browser_dist/theme-init.js browser_dist/assets
var browserBundle embed.FS

func init() {
	browserAssets, _ = fs.Sub(browserBundle, "browser_dist")
}
