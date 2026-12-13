package http

import (
	stdhttp "net/http"

	"attendancething/internal/repo"
)

type posterPageData struct {
	User       repo.AdminUser
	CSRF       string
	Active     string
	Event      eventView
	CheckinURL string
}

// eventPoster is GET /admin/events/{id}/poster (event_admin+): a printable
// A4-portrait sheet with the event name, venue, configured-zone window,
// check-in instructions and the QR image (same-origin <img>, so the admin
// session authorizes it). The event code is never printed — staff hand it
// out at the venue. Cache-Control: no-store; print CSS in app.css hides
// the admin chrome (@media print), §9.
func (s *Server) eventPoster(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	ev, ok := s.eventByPathID(w, r, "event poster")
	if !ok {
		return
	}
	user, _, _ := adminFromContext(r)
	w.Header().Set("Cache-Control", "no-store")
	s.renderAdmin(w, s.adminTemplate(adminPosterPage), posterPageData{
		User: user, CSRF: rawCSRF(r), Active: "events",
		Event:      eventViewOf(ev, s.locationOrUTC()),
		CheckinURL: s.checkinURL(r, ev.ID),
	})
}
