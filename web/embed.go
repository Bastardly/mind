// Package web embeds the browser UI.
package web

import (
	"embed"
	"io/fs"
)

//go:embed index.html app.js style.css vendor
var files embed.FS

func FS() fs.FS { return files }
