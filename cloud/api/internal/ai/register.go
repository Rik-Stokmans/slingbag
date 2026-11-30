package ai

import (
	"net/http"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
)

// Register zet de routes van dit pakket op mux: de AI-gateway voor apparaten en de
// AI-instellingen en kosten voor medewerkers.
func Register(mux *http.ServeMux, d *app.Deps) {
	NewService(d, nil).Routes(mux, d)
}
