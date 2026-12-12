// Package web embeds the HTML templates and static assets served by the
// binary. No external fonts or requests: everything is in the embed.
package web

import (
	"embed"
	"html/template"
	"io/fs"
)

//go:embed templates static
var FS embed.FS

// StaticFS returns the web/static tree rooted at /.
func StaticFS() fs.FS {
	sub, err := fs.Sub(FS, "static")
	if err != nil {
		panic(err)
	}
	return sub
}

// Templates parses the base layout and error page into one template set.
// Pages render by executing the "base" template.
func Templates() (*template.Template, error) {
	return template.ParseFS(FS, "templates/base.html", "templates/error.html")
}
