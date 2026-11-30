package templates

import (
	"net/http"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
)

// Register zet de routes van dit pakket op mux. Nog leeg: zie doc.go voor wat er moet komen.
func Register(mux *http.ServeMux, d *app.Deps) {
	_ = mux
	_ = d
}
