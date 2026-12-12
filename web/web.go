// Package web embeds the HTML templates and static assets served by the
// binary. No external fonts or requests: everything is in the embed.
package web

import (
	"embed"
	"html/template"
	"io/fs"
)

//go:embed templates static
var assets embed.FS

// StaticFS returns the web/static tree rooted at /.
func StaticFS() fs.FS {
	sub, err := fs.Sub(assets, "static")
	if err != nil {
		panic(err)
	}
	return sub
}

// Templates parses the base layout and error page into one template set.
// Pages render by executing the "base" template.
func Templates() (*template.Template, error) {
	return template.ParseFS(assets, "templates/base.html", "templates/error.html")
}

// LoginTemplates parses the base layout and the login page into their own
// set: both pages define "title"/"content", which would collide in a
// single set. Pages render by executing the "base" template.
func LoginTemplates() (*template.Template, error) {
	return template.ParseFS(assets, "templates/base.html", "templates/login.html")
}

// AttendanceTemplates parses the base layout and the public check-in page
// into their own set (same title/content collision rule as login).
func AttendanceTemplates() (*template.Template, error) {
	return template.ParseFS(assets, "templates/base.html", "templates/attendance.html")
}

// ResultTemplates parses the base layout and the attendance-recorded page
// into their own set.
func ResultTemplates() (*template.Template, error) {
	return template.ParseFS(assets, "templates/base.html", "templates/result.html")
}
