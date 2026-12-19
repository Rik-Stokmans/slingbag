package org

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org/req"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
)

// Audit schrijft een regel in het auditlog van de organisatie uit de context, met als actor de
// ingelogde medewerker of het apparaat en het request-id. Gebruik het binnen db.WithOrgTx, zodat
// de regel samen met de wijziging (of het lezen) wordt vastgelegd.
//
// Zet in details nooit namen of andere persoonsgegevens van cliënten (geen display_name);
// id's en codes zijn genoeg.
func Audit(ctx context.Context, tx pgx.Tx, action, entityType, entityID string, details map[string]any) error {
	id, ok := auth.FromContext(ctx)
	if !ok {
		return fmt.Errorf("org.Audit: geen identiteit in de context")
	}
	if details == nil {
		details = map[string]any{}
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return err
	}
	var userID, deviceID, entity, requestID *string
	if id.UserID != "" {
		userID = &id.UserID
	}
	if id.DeviceID != "" {
		deviceID = &id.DeviceID
	}
	if entityID != "" {
		entity = &entityID
	}
	if rid := httpx.RequestID(ctx); rid != "" {
		requestID = &rid
	}
	_, err = tx.Exec(ctx, `INSERT INTO audit_log (org_id, actor_user_id, actor_device_id, action, entity_type, entity_id, details, request_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, id.OrgID, userID, deviceID, action, entityType, entity, raw, requestID)
	return err
}

// AuditEntry is één regel uit het auditlog (openapi: AuditEntry).
type AuditEntry struct {
	ID            int64          `json:"id"`
	ActorUserID   *string        `json:"actor_user_id"`
	ActorDeviceID *string        `json:"actor_device_id"`
	Action        string         `json:"action"`
	EntityType    string         `json:"entity_type"`
	EntityID      *string        `json:"entity_id"`
	Details       map[string]any `json:"details"`
	RequestID     *string        `json:"request_id"`
	CreatedAt     time.Time      `json:"created_at"`
}

func listAuditLog(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		q := r.URL.Query()
		limit := 50
		if v := q.Get("limit"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > 200 {
				return httpx.Validation(req.Fields{"limit": "Kies een aantal van 1 tot en met 200."})
			}
			limit = n
		}
		var cursor *int64
		if v := q.Get("cursor"); v != "" {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil || n < 1 {
				return httpx.BadRequest("De cursor is ongeldig.")
			}
			cursor = &n
		}
		var entityType, entityID *string
		if v := q.Get("entity_type"); v != "" {
			entityType = &v
		}
		if v := q.Get("entity_id"); v != "" {
			entityID = &v
		}
		items := []AuditEntry{}
		err := db.WithOrgTx(r.Context(), d.DB, auth.MustFromContext(r.Context()).Scope(), func(tx pgx.Tx) error {
			rows, err := tx.Query(r.Context(), `SELECT id, actor_user_id::text, actor_device_id::text, action, entity_type,
					entity_id, details, request_id, created_at
				FROM audit_log
				WHERE ($1::bigint IS NULL OR id < $1)
				  AND ($2::text IS NULL OR entity_type = $2)
				  AND ($3::text IS NULL OR entity_id = $3)
				ORDER BY id DESC
				LIMIT $4`, cursor, entityType, entityID, limit+1)
			if err != nil {
				return err
			}
			items, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (AuditEntry, error) {
				var e AuditEntry
				err := row.Scan(&e.ID, &e.ActorUserID, &e.ActorDeviceID, &e.Action, &e.EntityType,
					&e.EntityID, &e.Details, &e.RequestID, &e.CreatedAt)
				return e, err
			})
			return err
		})
		if err != nil {
			return err
		}
		var next *string
		if len(items) > limit {
			items = items[:limit]
			c := strconv.FormatInt(items[len(items)-1].ID, 10)
			next = &c
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "next_cursor": next})
		return nil
	}
}
