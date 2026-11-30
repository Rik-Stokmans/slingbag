package org

import (
	"net/http"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org/req"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
)

// Register zet de routes van dit pakket op mux (tag "org" in openapi.yaml).
func Register(mux *http.ServeMux, d *app.Deps) {
	h := func(fn func(*app.Deps) httpx.HandlerFunc) httpx.HandlerFunc {
		return req.NeedDB(func() bool { return d.DB != nil }, fn(d))
	}
	mux.Handle("GET /v1/org", d.Staff(h(getOrganisation)))
	mux.Handle("PATCH /v1/org", d.Admin(h(updateOrganisation)))

	mux.Handle("GET /v1/locations", d.Staff(h(listLocations)))
	mux.Handle("POST /v1/locations", d.Admin(h(createLocation)))
	mux.Handle("GET /v1/locations/{locationId}", d.Staff(h(getLocation)))
	mux.Handle("PATCH /v1/locations/{locationId}", d.Admin(h(updateLocation)))
	mux.Handle("DELETE /v1/locations/{locationId}", d.Admin(h(archiveLocation)))

	mux.Handle("GET /v1/staff", d.Staff(h(listStaff)))
	mux.Handle("POST /v1/staff", d.Admin(h(addStaff)))
	mux.Handle("PATCH /v1/staff/{userId}", d.Admin(h(updateStaff)))
	mux.Handle("DELETE /v1/staff/{userId}", d.Admin(h(removeStaff)))

	mux.Handle("GET /v1/audit-log", d.Admin(h(listAuditLog)))
}
