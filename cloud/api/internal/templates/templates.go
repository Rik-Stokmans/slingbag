package templates

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org/req"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
)

// Template is een sjabloon zonder inhoud (openapi: Template).
type Template struct {
	ID            string     `json:"id"`
	Slug          string     `json:"slug"`
	Title         string     `json:"title"`
	Description   string     `json:"description"`
	Category      string     `json:"category"`
	LatestVersion int        `json:"latest_version"`
	HasDraft      bool       `json:"has_draft"`
	CreatedAt     time.Time  `json:"created_at"`
	ArchivedAt    *time.Time `json:"archived_at"`
}

// Version is een onveranderlijke versie (openapi: TemplateVersion).
type Version struct {
	ID         string          `json:"id"`
	TemplateID string          `json:"template_id"`
	Version    int             `json:"version"`
	Content    json.RawMessage `json:"content"`
	ChangeNote string          `json:"change_note"`
	CreatedBy  *string         `json:"created_by"`
	CreatedAt  time.Time       `json:"created_at"`
}

// Draft is het concept van de volgende versie (openapi: TemplateDraft).
type Draft struct {
	TemplateID  string          `json:"template_id"`
	BaseVersion int             `json:"base_version"`
	Content     json.RawMessage `json:"content"`
	ChangeNote  string          `json:"change_note"`
	UpdatedBy   *string         `json:"updated_by"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

// Detail is een sjabloon met de nieuwste versie (openapi: TemplateDetail).
type Detail struct {
	Template
	Latest       Version `json:"latest"`
	ClientsUsing int     `json:"clients_using"`
	Draft        *Draft  `json:"draft"`
}

const (
	msgNotFound        = "Dit sjabloon bestaat niet."
	msgVersionNotFound = "Deze versie van het sjabloon bestaat niet."
	msgDraftNotFound   = "Er is geen concept voor dit sjabloon."
)

var slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

const templateColumns = `id::text, slug, title, description, category, latest_version, draft_content IS NOT NULL, created_at, archived_at`

func scanTemplate(row pgx.Row) (Template, error) {
	var t Template
	err := row.Scan(&t.ID, &t.Slug, &t.Title, &t.Description, &t.Category, &t.LatestVersion, &t.HasDraft, &t.CreatedAt, &t.ArchivedAt)
	return t, err
}

const versionColumns = `id::text, template_id::text, version, content, change_note, created_by::text, created_at`

func scanVersion(row pgx.Row) (Version, error) {
	var v Version
	err := row.Scan(&v.ID, &v.TemplateID, &v.Version, &v.Content, &v.ChangeNote, &v.CreatedBy, &v.CreatedAt)
	return v, err
}

func notFound(err error, msg string) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.NotFound(msg)
	}
	return err
}

// loadTemplate leest een sjabloon; met lock wordt de rij vergrendeld (voor een nieuwe versie).
func loadTemplate(ctx context.Context, tx pgx.Tx, id string, lock bool) (Template, error) {
	q := `SELECT ` + templateColumns + ` FROM activity_templates WHERE id = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	t, err := scanTemplate(tx.QueryRow(ctx, q, id))
	return t, notFound(err, msgNotFound)
}

// GetVersion leest één versie van een sjabloon (ook voor internal/clients).
func GetVersion(ctx context.Context, tx pgx.Tx, templateID string, version int) (Version, error) {
	v, err := scanVersion(tx.QueryRow(ctx, `SELECT `+versionColumns+` FROM template_versions
		WHERE template_id = $1 AND version = $2`, templateID, version))
	return v, notFound(err, msgVersionNotFound)
}

func listTemplates(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		archived := req.QueryBool(r, "include_archived", false)
		var category *string
		if c := strings.TrimSpace(r.URL.Query().Get("category")); c != "" {
			category = &c
		}
		items := []Template{}
		err := db.WithOrgTx(r.Context(), d.DB, req.Scope(r), func(tx pgx.Tx) error {
			rows, err := tx.Query(r.Context(), `SELECT `+templateColumns+` FROM activity_templates
				WHERE ($1 OR archived_at IS NULL) AND ($2::text IS NULL OR category = $2)
				ORDER BY archived_at NULLS FIRST, lower(title), id`, archived, category)
			if err != nil {
				return err
			}
			items, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Template, error) { return scanTemplate(row) })
			return err
		})
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
		return nil
	}
}

// contentInput leest, normaliseert en valideert de inhoud van een versie of concept.
func contentInput(raw json.RawMessage, f req.Fields) []byte {
	if len(raw) == 0 || string(raw) == "null" {
		f.Add("content", "De inhoud ontbreekt.")
		return nil
	}
	c, err := ParseContent(raw)
	if err != nil {
		f.Add("content", "De inhoud heeft niet de vorm van een activiteit: "+err.Error())
		return nil
	}
	c.Normalize()
	for k, v := range c.Validate("content") {
		f.Add(k, v)
	}
	return c.JSON()
}

func checkChangeNote(note *string, f req.Fields) {
	*note = strings.TrimSpace(*note)
	if utf8.RuneCountInString(*note) > 500 {
		f.Add("change_note", "De toelichting mag hooguit 500 tekens hebben.")
	}
}

func createTemplate(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			Slug        string          `json:"slug"`
			Title       string          `json:"title"`
			Description string          `json:"description"`
			Category    string          `json:"category"`
			Content     json.RawMessage `json:"content"`
		}
		if err := httpx.DecodeJSON(w, r, &in); err != nil {
			return err
		}
		f := req.Fields{}
		in.Slug = strings.TrimSpace(in.Slug)
		if !slugPattern.MatchString(in.Slug) {
			f.Add("slug", "Gebruik 1-32 kleine letters, cijfers, - of _ (beginnend met een letter of cijfer).")
		}
		checkMeta(&in.Title, &in.Description, &in.Category, f)
		if in.Category == "" {
			in.Category = "overig"
		}
		content := contentInput(in.Content, f)
		if err := f.Err(); err != nil {
			return err
		}
		scope := req.Scope(r)
		var t Template
		err := db.WithOrgTx(r.Context(), d.DB, scope, func(tx pgx.Tx) error {
			var err error
			t, err = scanTemplate(tx.QueryRow(r.Context(), `INSERT INTO activity_templates
					(org_id, slug, title, description, category, latest_version, created_by)
				VALUES ($1, $2, $3, $4, $5, 1, $6) RETURNING `+templateColumns,
				scope.OrgID, in.Slug, in.Title, in.Description, in.Category, nullable(scope.UserID)))
			if db.IsUniqueViolation(err) {
				return httpx.Conflict("Er is al een sjabloon met deze slug.")
			}
			if err != nil {
				return err
			}
			if _, err := tx.Exec(r.Context(), `INSERT INTO template_versions (org_id, template_id, version, content, created_by)
				VALUES ($1, $2, 1, $3, $4)`, scope.OrgID, t.ID, content, nullable(scope.UserID)); err != nil {
				return err
			}
			return org.Audit(r.Context(), tx, "template.created", "template", t.ID, map[string]any{"slug": t.Slug, "version": 1})
		})
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusCreated, t)
		return nil
	}
}

func checkMeta(title, description, category *string, f req.Fields) {
	if title != nil {
		*title = strings.TrimSpace(*title)
		if n := utf8.RuneCountInString(*title); n < 1 || n > 120 {
			f.Add("title", "Geef een titel van 1 tot 120 tekens.")
		}
	}
	if description != nil {
		*description = strings.TrimSpace(*description)
		if utf8.RuneCountInString(*description) > 2000 {
			f.Add("description", "De beschrijving mag hooguit 2000 tekens hebben.")
		}
	}
	if category != nil {
		*category = strings.ToLower(strings.TrimSpace(*category))
		if utf8.RuneCountInString(*category) > 40 {
			f.Add("category", "De categorie mag hooguit 40 tekens hebben.")
		}
	}
}

func getTemplate(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, err := req.PathUUID(r, "templateId", msgNotFound)
		if err != nil {
			return err
		}
		var out Detail
		err = db.WithOrgTx(r.Context(), d.DB, req.Scope(r), func(tx pgx.Tx) error {
			if out.Template, err = loadTemplate(r.Context(), tx, id, false); err != nil {
				return err
			}
			if out.Latest, err = GetVersion(r.Context(), tx, id, out.Template.LatestVersion); err != nil {
				return err
			}
			if err := tx.QueryRow(r.Context(), `SELECT count(*) FROM client_activities WHERE template_id = $1`, id).
				Scan(&out.ClientsUsing); err != nil {
				return err
			}
			out.Draft, err = loadDraft(r.Context(), tx, id)
			return err
		})
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, out)
		return nil
	}
}

func updateTemplate(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, err := req.PathUUID(r, "templateId", msgNotFound)
		if err != nil {
			return err
		}
		var in struct {
			Title       *string `json:"title"`
			Description *string `json:"description"`
			Category    *string `json:"category"`
		}
		if err := httpx.DecodeJSON(w, r, &in); err != nil {
			return err
		}
		f := req.Fields{}
		checkMeta(in.Title, in.Description, in.Category, f)
		if in.Category != nil && *in.Category == "" {
			*in.Category = "overig"
		}
		if err := f.Err(); err != nil {
			return err
		}
		var t Template
		err = db.WithOrgTx(r.Context(), d.DB, req.Scope(r), func(tx pgx.Tx) error {
			t, err = scanTemplate(tx.QueryRow(r.Context(), `UPDATE activity_templates
				SET title = coalesce($2, title), description = coalesce($3, description), category = coalesce($4, category)
				WHERE id = $1 RETURNING `+templateColumns, id, in.Title, in.Description, in.Category))
			if err != nil {
				return notFound(err, msgNotFound)
			}
			return org.Audit(r.Context(), tx, "template.updated", "template", id, nil)
		})
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, t)
		return nil
	}
}

func archiveTemplate(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, err := req.PathUUID(r, "templateId", msgNotFound)
		if err != nil {
			return err
		}
		var t Template
		err = db.WithOrgTx(r.Context(), d.DB, req.Scope(r), func(tx pgx.Tx) error {
			t, err = scanTemplate(tx.QueryRow(r.Context(), `UPDATE activity_templates SET archived_at = coalesce(archived_at, now())
				WHERE id = $1 RETURNING `+templateColumns, id))
			if err != nil {
				return notFound(err, msgNotFound)
			}
			return org.Audit(r.Context(), tx, "template.archived", "template", id, nil)
		})
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, t)
		return nil
	}
}

func listVersions(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, err := req.PathUUID(r, "templateId", msgNotFound)
		if err != nil {
			return err
		}
		items := []Version{}
		err = db.WithOrgTx(r.Context(), d.DB, req.Scope(r), func(tx pgx.Tx) error {
			if _, err := loadTemplate(r.Context(), tx, id, false); err != nil {
				return err
			}
			rows, err := tx.Query(r.Context(), `SELECT `+versionColumns+` FROM template_versions
				WHERE template_id = $1 ORDER BY version DESC`, id)
			if err != nil {
				return err
			}
			items, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Version, error) { return scanVersion(row) })
			return err
		})
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
		return nil
	}
}

func getVersion(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, err := req.PathUUID(r, "templateId", msgNotFound)
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(r.PathValue("version"))
		if err != nil || n < 1 {
			return httpx.NotFound(msgVersionNotFound)
		}
		var v Version
		err = db.WithOrgTx(r.Context(), d.DB, req.Scope(r), func(tx pgx.Tx) error {
			v, err = GetVersion(r.Context(), tx, id, n)
			return err
		})
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, v)
		return nil
	}
}

// publish maakt een nieuwe, onveranderlijke versie en verhoogt latest_version in dezelfde
// transactie. t moet vergrendeld gelezen zijn (loadTemplate met lock).
func publish(ctx context.Context, tx pgx.Tx, scope db.Scope, t Template, content []byte, note, action string) (Version, error) {
	if t.ArchivedAt != nil {
		return Version{}, httpx.Conflict("Dit sjabloon is gearchiveerd; er kunnen geen nieuwe versies bij.")
	}
	next := t.LatestVersion + 1
	v, err := scanVersion(tx.QueryRow(ctx, `INSERT INTO template_versions (org_id, template_id, version, content, change_note, created_by)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING `+versionColumns, scope.OrgID, t.ID, next, content, note, nullable(scope.UserID)))
	if err != nil {
		return v, err
	}
	if _, err := tx.Exec(ctx, `UPDATE activity_templates SET latest_version = $2 WHERE id = $1`, t.ID, next); err != nil {
		return v, err
	}
	return v, org.Audit(ctx, tx, action, "template", t.ID, map[string]any{"version": next})
}

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func createVersion(d *app.Deps) httpx.HandlerFunc {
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
		var v Version
		err = db.WithOrgTx(r.Context(), d.DB, scope, func(tx pgx.Tx) error {
			t, err := loadTemplate(r.Context(), tx, id, true)
			if err != nil {
				return err
			}
			v, err = publish(r.Context(), tx, scope, t, content, in.ChangeNote, "template.version_created")
			return err
		})
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusCreated, v)
		return nil
	}
}
