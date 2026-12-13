package http

import (
	"bytes"
	stdhttp "net/http"
	"time"

	"github.com/jung-kurt/gofpdf/v2"

	"attendancething/internal/repo"
)

// pdfReportWidths are Python's column widths in mm (app/main.py:423).
var pdfReportWidths = []float64{28, 48, 25, 15, 20, 25, 22, 24}

// buildReportPDF renders the landscape A4 attendance report (Python
// pdf_report, app/main.py:403-441) through jung-kurt/gofpdf: title block
// on page 1, the header row repeated on every page (SetHeaderFunc with
// auto page breaks), generated-timestamp + Page N/M footer. User text
// passes the cp1252 Unicode translator, so Latin-1 accents (José, Ñuble)
// render correctly and anything outside cp1252 degrades to the
// translator's replacement glyph — the §9-logged font limitation.
// Kept separate from the handler so tests pin the table layer, the %PDF
// magic and the page count without a PDF text extractor.
func buildReportPDF(ev repo.Event, rows []repo.ReportRow, loc *time.Location, now time.Time) ([]byte, error) {
	pdf := gofpdf.New("L", "mm", "A4", "")
	pdf.SetMargins(12, 12, 12)
	pdf.SetAutoPageBreak(true, 18)
	pdf.AliasNbPages("{nb}")
	tr := pdf.UnicodeTranslatorFromDescriptor("")
	generated := "Generated locally " + now.In(loc).Format("2006-01-02 03:04 PM")

	headerRow := func() {
		pdf.SetFont("helvetica", "B", 8)
		pdf.SetFillColor(0x12, 0x3B, 0x5D)
		pdf.SetTextColor(0xFF, 0xFF, 0xFF)
		for i, h := range pdfReportHeader {
			pdf.CellFormat(pdfReportWidths[i], 6, tr(h), "1", 0, "L", true, 0, "")
		}
		pdf.Ln(6)
		pdf.SetTextColor(0x00, 0x00, 0x00)
	}
	pdf.SetHeaderFunc(func() {
		if pdf.PageNo() == 1 {
			pdf.SetFont("helvetica", "B", 18)
			pdf.CellFormat(0, 10, tr(ev.Name), "", 1, "L", false, 0, "")
			pdf.SetFont("helvetica", "", 11)
			pdf.CellFormat(0, 6, tr(ev.Venue+" - "+eventDateISO(ev)), "", 1, "L", false, 0, "")
			pdf.Ln(6)
		}
		headerRow()
	})
	pdf.SetFooterFunc(func() {
		pdf.SetY(-12)
		pdf.SetFont("helvetica", "", 8)
		pdf.SetTextColor(0x56, 0x67, 0x73)
		pdf.CellFormat(0, 5, tr(generated), "", 0, "L", false, 0, "")
		pdf.SetX(12)
		pdf.CellFormat(261, 5, tr("Page ")+pdfPageNo(pdf)+tr(" / ")+"{nb}", "", 0, "R", false, 0, "")
		pdf.SetTextColor(0x00, 0x00, 0x00)
	})
	pdf.AddPage()
	pdf.SetFont("helvetica", "", 8)
	for i, row := range rows {
		if i%2 == 1 {
			pdf.SetFillColor(0xF2, 0xF6, 0xF8)
		} else {
			pdf.SetFillColor(0xFF, 0xFF, 0xFF)
		}
		cells := reportCells(row, loc, "03:04 PM", "-", "-")
		for j, c := range cells {
			pdf.CellFormat(pdfReportWidths[j], 6, tr(c), "1", 0, "L", true, 0, "")
		}
		pdf.Ln(6)
	}
	var buf bytes.Buffer
	if err := pdf.Output(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// pdfPageNo renders the current page number (gofpdf has no PageNoStr).
func pdfPageNo(pdf *gofpdf.Fpdf) string {
	n := pdf.PageNo()
	out := ""
	for n > 0 {
		out = string(rune('0'+n%10)) + out
		n /= 10
	}
	if out == "" {
		return "0"
	}
	return out
}

// pdfReport is GET /admin/events/{id}/report.pdf (app/main.py:403-441):
// viewer minimum, 404 for an unknown event (the CSV/PDF divergence D10),
// report_exported audit. The PDF is built in memory first so a build or
// audit failure can still answer 500 before any byte is sent.
func (s *Server) pdfReport(w stdhttp.ResponseWriter, r *stdhttp.Request) {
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
		s.eventError(w, "pdf report", err)
		return
	}
	var rows []repo.ReportRow
	if err := s.store.ForEachReportRow(r.Context(), id, func(row repo.ReportRow) error {
		rows = append(rows, row)
		return nil
	}); err != nil {
		s.logger.Error("pdf report rows", "error", err)
		s.internalError(w)
		return
	}
	body, err := buildReportPDF(ev, rows, s.locationOrUTC(), s.now())
	if err != nil {
		s.logger.Error("build pdf report", "error", err)
		s.internalError(w)
		return
	}
	user, _, _ := adminFromContext(r)
	if _, err := s.store.AppendAudit(r.Context(), repo.AuditLog{
		Timestamp: s.now(), AdminUserID: &user.ID, EventID: &id,
		Action: "report_exported", Result: "success",
		MetadataJSON: metadataAny(map[string]string{"format": "pdf"}),
	}); err != nil {
		s.logger.Error("audit pdf export", "error", err)
		s.internalError(w)
		return
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `attachment; filename="`+reportFilenameBase(id)+`.pdf"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(body)
}
