package templates

import (
	"net/http"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org/req"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
)

// Register zet de routes van dit pakket op mux (tag "templates" in openapi.yaml).
// Lezen mag iedere medewerker; wijzigen alleen admin en begeleider.
func Register(mux *http.ServeMux, d *app.Deps) {
	h := func(fn func(*app.Deps) httpx.HandlerFunc) httpx.HandlerFunc {
		return req.NeedDB(func() bool { return d.DB != nil }, fn(d))
	}
	mux.Handle("GET /v1/templates", d.Staff(h(listTemplates)))
	mux.Handle("POST /v1/templates", d.Writer(h(createTemplate)))
	mux.Handle("GET /v1/templates/{templateId}", d.Staff(h(getTemplate)))
	mux.Handle("PATCH /v1/templates/{templateId}", d.Writer(h(updateTemplate)))
	mux.Handle("POST /v1/templates/{templateId}/archive", d.Writer(h(archiveTemplate)))
	mux.Handle("GET /v1/templates/{templateId}/versions", d.Staff(h(listVersions)))
	mux.Handle("POST /v1/templates/{templateId}/versions", d.Writer(h(createVersion)))
	mux.Handle("GET /v1/templates/{templateId}/versions/{version}", d.Staff(h(getVersion)))

	mux.Handle("GET /v1/templates/{templateId}/draft", d.Staff(h(getDraft)))
	mux.Handle("PUT /v1/templates/{templateId}/draft", d.Writer(h(saveDraft)))
	mux.Handle("DELETE /v1/templates/{templateId}/draft", d.Writer(h(discardDraft)))
	mux.Handle("POST /v1/templates/{templateId}/draft/publish", d.Writer(h(publishDraft)))
}
