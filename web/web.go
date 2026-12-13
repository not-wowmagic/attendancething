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

// AdminPages holds one template set per admin page. Each page defines
// "title"/"content" over templates/admin_base.html, so pages cannot share a
// set (the same collision rule as login/public pages).
type AdminPages struct {
	Dashboard       *template.Template
	Events          *template.Template
	EventDetail     *template.Template
	EventForm       *template.Template
	Poster          *template.Template
	Students        *template.Template
	StudentsImport  *template.Template
	StudentPIN      *template.Template
	StudentForm     *template.Template
	Sessions        *template.Template
	Users           *template.Template
	AccountPassword *template.Template
	Audit           *template.Template
	BulkAssign      *template.Template
	Backups         *template.Template
	PrunePreview    *template.Template
}

// AdminTemplates parses the admin layout with each admin page.
func AdminTemplates() (*AdminPages, error) {
	pages := &AdminPages{}
	for _, p := range []struct {
		file string
		dst  **template.Template
	}{
		{"admin_dashboard.html", &pages.Dashboard},
		{"admin_events.html", &pages.Events},
		{"admin_event_detail.html", &pages.EventDetail},
		{"admin_event_form.html", &pages.EventForm},
		{"admin_poster.html", &pages.Poster},
		{"admin_students.html", &pages.Students},
		{"admin_students_import.html", &pages.StudentsImport},
		{"admin_student_pin.html", &pages.StudentPIN},
		{"admin_student_form.html", &pages.StudentForm},
		{"admin_sessions.html", &pages.Sessions},
		{"admin_users.html", &pages.Users},
		{"admin_account_password.html", &pages.AccountPassword},
		{"admin_audit.html", &pages.Audit},
		{"admin_bulk_assign.html", &pages.BulkAssign},
		{"admin_backups.html", &pages.Backups},
		{"admin_prune_preview.html", &pages.PrunePreview},
	} {
		tmpl, err := template.ParseFS(assets, "templates/admin_base.html", "templates/pager.html", "templates/"+p.file)
		if err != nil {
			return nil, err
		}
		*p.dst = tmpl
	}
	return pages, nil
}
