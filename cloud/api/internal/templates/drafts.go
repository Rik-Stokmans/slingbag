package templates

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org/req"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
)

// loadDraft geeft het concept van een sjabloon, of nil als er geen is.
func loadDraft(ctx context.Context, tx pgx.Tx, templateID string) (*Draft, error) {
	var dr Draft
	var content []byte
	var base *int
	var updated *time.Time
	err := tx.QueryRow(ctx, `SELECT id::text, draft_content, draft_change_note, draft_base_version, draft_updated_by::text, draft_updated_at
		FROM activity_templates WHERE id = $1`, templateID).
		Scan(&dr.TemplateID, &content, &dr.ChangeNote, &base, &dr.UpdatedBy, &updated)
	if err != nil {
		return nil, notFound(err, msgNotFound)
	}
	if content == nil {
		return nil, nil
	}
	dr.Content = content
	if base != nil {
		dr.BaseVersion = *base
	}
	if updated != nil {
		dr.UpdatedAt = *updated
	}
	return &dr, nil
}

func getDraft(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, err := req.PathUUID(r, "templateId", msgNotFound)
		if err != nil {
			return err
		}
		var dr *Draft
		err = db.WithOrgTx(r.Context(), d.DB, req.Scope(r), func(tx pgx.Tx) error {
			if _, err := loadTemplate(r.Context(), tx, id, false); err != nil {
				return err
			}
			dr, err = loadDraft(r.Context(), tx, id)
			return err
		})
		if err != nil {
			return err
		}
		if dr == nil {
			return httpx.NotFound(msgDraftNotFound)
		}
		httpx.WriteJSON(w, http.StatusOK, dr)
		return nil
	}
}

func saveDraft(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, err := req.PathUUID(r, "templateId", msgNotFound)
		if err != nil {
			return err
		}
		var in struct {
			Content    json.RawMessage `json:"content"`
			ChangeNote string          `json:"change_note"`
		}
		if err := httpx.DecodeJSON(w, r, &in); err != nil {
			return err
		}
		f := req.Fields{}
		content := contentInput(in.Content, f)
		checkChangeNote(&in.ChangeNote, f)
		if err := f.Err(); err != nil {
			return err
		}
		scope := req.Scope(r)
		var dr *Draft
		err = db.WithOrgTx(r.Context(), d.DB, scope, func(tx pgx.Tx) error {
			t, err := loadTemplate(r.Context(), tx, id, true)
			if err != nil {
				return err
			}
			if t.ArchivedAt != nil {
				return httpx.Conflict("Dit sjabloon is gearchiveerd; er kunnen geen nieuwe versies bij.")
			}
			if _, err := tx.Exec(r.Context(), `UPDATE activity_templates SET draft_content = $2, draft_change_note = $3,
					draft_base_version = latest_version, draft_updated_by = $4, draft_updated_at = now()
				WHERE id = $1`, id, content, in.ChangeNote, nullable(scope.UserID)); err != nil {
				return err
			}
			if err := org.Audit(r.Context(), tx, "template.draft_saved", "template", id, map[string]any{"base_version": t.LatestVersion}); err != nil {
				return err
			}
			dr, err = loadDraft(r.Context(), tx, id)
			return err
		})
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, dr)
		return nil
	}
}

func clearDraft(ctx context.Context, tx pgx.Tx, id string) error {
	_, err := tx.Exec(ctx, `UPDATE activity_templates SET draft_content = NULL, draft_change_note = '',
		draft_base_version = NULL, draft_updated_by = NULL, draft_updated_at = NULL WHERE id = $1`, id)
	return err
}

func discardDraft(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, err := req.PathUUID(r, "templateId", msgNotFound)
		if err != nil {
			return err
		}
		err = db.WithOrgTx(r.Context(), d.DB, req.Scope(r), func(tx pgx.Tx) error {
			if _, err := loadTemplate(r.Context(), tx, id, true); err != nil {
				return err
			}
			dr, err := loadDraft(r.Context(), tx, id)
			if err != nil {
				return err
			}
			if dr == nil {
				return httpx.NotFound(msgDraftNotFound)
			}
			if err := clearDraft(r.Context(), tx, id); err != nil {
				return err
			}
			return org.Audit(r.Context(), tx, "template.draft_discarded", "template", id, nil)
		})
		if err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}

func publishDraft(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, err := req.PathUUID(r, "templateId", msgNotFound)
		if err != nil {
			return err
		}
		scope := req.Scope(r)
		var v Version
		err = db.WithOrgTx(r.Context(), d.DB, scope, func(tx pgx.Tx) error {
			t, err := loadTemplate(r.Context(), tx, id, true)
			if err != nil {
				return err
			}
			dr, err := loadDraft(r.Context(), tx, id)
			if err != nil {
				return err
			}
			if dr == nil {
				return httpx.NotFound(msgDraftNotFound)
			}
			if dr.BaseVersion != t.LatestVersion {
				e := httpx.Conflict("Er is een nieuwere versie gepubliceerd sinds dit concept is opgeslagen. Controleer het concept en sla het opnieuw op.")
				e.Details = map[string]any{"base_version": dr.BaseVersion, "latest_version": t.LatestVersion}
				return e
			}
			if v, err = publish(r.Context(), tx, scope, t, dr.Content, dr.ChangeNote, "template.draft_published"); err != nil {
				return err
			}
			return clearDraft(r.Context(), tx, id)
		})
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusCreated, v)
		return nil
	}
}
