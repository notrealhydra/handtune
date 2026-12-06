// Package web embeds the browser UI so the server ships as a single binary.
package web

import (
	"embed"
	"io/fs"
)

//go:embed static
var content embed.FS

// FS returns the UI files rooted at the static directory.
func FS() fs.FS {
	sub, err := fs.Sub(content, "static")
	if err != nil {
		panic(err) // cannot happen: "static" is embedded above
	}
	return sub
}
