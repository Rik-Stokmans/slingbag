package clients

import (
	"net/http"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org/req"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
)

// Register zet de routes van dit pakket op mux (tag "clients" in openapi.yaml).
// Lezen mag iedere medewerker (en komt in het auditlog); wijzigen alleen admin en begeleider.
func Register(mux *http.ServeMux, d *app.Deps) {
	h := func(fn func(*app.Deps) httpx.HandlerFunc) httpx.HandlerFunc {
		return req.NeedDB(func() bool { return d.DB != nil }, fn(d))
	}
	mux.Handle("GET /v1/clients", d.Staff(h(listClients)))
	mux.Handle("POST /v1/clients", d.Writer(h(createClient)))
	mux.Handle("GET /v1/clients/{clientId}", d.Staff(h(getClient)))
	mux.Handle("PATCH /v1/clients/{clientId}", d.Writer(h(updateClient)))
	mux.Handle("POST /v1/clients/{clientId}/archive", d.Writer(h(archiveClient)))

	mux.Handle("GET /v1/clients/{clientId}/activities", d.Staff(h(listActivities)))
	mux.Handle("POST /v1/clients/{clientId}/activities", d.Writer(h(addActivity)))
	mux.Handle("GET /v1/clients/{clientId}/activities/{activityId}", d.Staff(h(getActivity)))
	mux.Handle("PATCH /v1/clients/{clientId}/activities/{activityId}", d.Writer(h(updateActivity)))
	mux.Handle("DELETE /v1/clients/{clientId}/activities/{activityId}", d.Writer(h(removeActivity)))
	mux.Handle("POST /v1/clients/{clientId}/activities/{activityId}/upgrade", d.Writer(h(upgradeActivity)))
	mux.Handle("GET /v1/clients/{clientId}/activities/{activityId}/upgrade-preview", d.Staff(h(previewUpgrade)))

	mux.Handle("GET /v1/clients/{clientId}/profiles", d.Staff(h(listProfiles)))
	mux.Handle("POST /v1/clients/{clientId}/profiles", d.Writer(h(createProfile)))
	mux.Handle("PATCH /v1/clients/{clientId}/profiles/{profileId}", d.Writer(h(updateProfile)))
	mux.Handle("DELETE /v1/clients/{clientId}/profiles/{profileId}", d.Writer(h(deleteProfile)))

	mux.Handle("GET /v1/clients/{clientId}/schedules", d.Staff(h(listSchedules)))
	mux.Handle("POST /v1/clients/{clientId}/schedules", d.Writer(h(createSchedule)))
	mux.Handle("PATCH /v1/clients/{clientId}/schedules/{scheduleId}", d.Writer(h(updateSchedule)))
	mux.Handle("DELETE /v1/clients/{clientId}/schedules/{scheduleId}", d.Writer(h(deleteSchedule)))
}
