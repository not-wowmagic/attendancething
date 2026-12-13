package http

import (
	stdhttp "net/http"
	"strconv"

	"github.com/skip2/go-qrcode"
)

// checkinURL builds the absolute public check-in URL a QR code encodes:
// scheme from the SecureCookies configuration (https when cookies are
// Secure, http otherwise — the no-internet LAN deployment serves plain
// HTTP), host from the request's Host header (the address this server is
// actually reached at, no X-Forwarded trust), path /?e=<event id> only.
// It carries no secret, code or PIN (§9).
func (s *Server) checkinURL(r *stdhttp.Request, eventID int64) string {
	scheme := "http"
	if s.cfg.SecureCookies {
		scheme = "https"
	}
	return scheme + "://" + r.Host + "/?e=" + strconv.FormatInt(eventID, 10)
}

// eventQR is GET /admin/events/{id}/qr.png (event_admin+): a PNG QR code
// encoding only the check-in URL above, generated server-side with
// github.com/skip2/go-qrcode (pure Go, no CGO; PNG only — the library has
// no SVG output, §9). Cache-Control: no-store. Not audited: the payload
// leaks only the public check-in URL, the same surface the event detail
// page and the printed poster already expose (§9).
func (s *Server) eventQR(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil {
		s.internalError(w)
		return
	}
	id, ok := pathID(r)
	if !ok {
		s.writeError(w, stdhttp.StatusNotFound, "Not found", msgEventNotFound)
		return
	}
	ev, err := s.store.GetEventByID(r.Context(), id)
	if err != nil {
		s.eventError(w, "event qr", err)
		return
	}
	qr, err := qrcode.New(s.checkinURL(r, ev.ID), qrcode.Medium)
	if err != nil {
		s.logger.Error("encode qr", "error", err)
		s.internalError(w)
		return
	}
	png, err := qr.PNG(256)
	if err != nil {
		s.logger.Error("render qr png", "error", err)
		s.internalError(w)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(png)
}
