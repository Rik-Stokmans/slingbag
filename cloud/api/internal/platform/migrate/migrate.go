// Package migrate voert de ingebedde SQL-migraties uit, op volgorde en elk één keer.
//
// Gebruik een verbinding als eigenaar van het schema (MIGRATE_DATABASE_URL), niet als app-rol.
// Een advisory lock voorkomt dat twee API-instanties tegelijk migreren.
package migrate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"log/slog"
	"regexp"
	"sort"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// lockID is een vast getal voor pg_advisory_xact_lock ("slingbag" in ASCII, ingekort).
const lockID int64 = 0x736c696e67626167

var namePattern = regexp.MustCompile(`^(\d{4})_[a-z0-9_]+\.sql$`)

// Migration is één SQL-bestand.
type Migration struct {
	Version  string // "0001"
	Name     string // bestandsnaam
	SQL      string
	Checksum string
}

// Load leest en sorteert de migraties uit fsys.
func Load(fsys fs.FS) ([]Migration, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, err
	}
	var out []Migration
	seen := map[string]string{}
	for _, e := range entries {
		if e.IsDir() || len(e.Name()) < 4 || e.Name()[len(e.Name())-4:] != ".sql" {
			continue
		}
		m := namePattern.FindStringSubmatch(e.Name())
		if m == nil {
			return nil, fmt.Errorf("migratie %q: naam moet NNNN_naam.sql zijn", e.Name())
		}
		if prev, dup := seen[m[1]]; dup {
			return nil, fmt.Errorf("migratienummer %s komt dubbel voor (%s en %s)", m[1], prev, e.Name())
		}
		seen[m[1]] = e.Name()
		data, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(data)
		out = append(out, Migration{Version: m[1], Name: e.Name(), SQL: string(data), Checksum: hex.EncodeToString(sum[:])})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	return out, nil
}

// Up voert alle nog niet uitgevoerde migraties uit en geeft de namen van de nieuwe terug.
// Een al uitgevoerde migratie met een andere checksum is een fout: bestanden nooit achteraf wijzigen.
func Up(ctx context.Context, pool *pgxpool.Pool, fsys fs.FS, log *slog.Logger) ([]string, error) {
	if log == nil {
		log = slog.Default()
	}
	migrations, err := Load(fsys)
	if err != nil {
		return nil, err
	}
	var applied []string
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, lockID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
			version    text PRIMARY KEY,
			name       text NOT NULL,
			checksum   text NOT NULL,
			applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
			return err
		}
		done := map[string]string{}
		rows, err := tx.Query(ctx, `SELECT version, checksum FROM schema_migrations`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var v, c string
			if err := rows.Scan(&v, &c); err != nil {
				return err
			}
			done[v] = c
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, m := range migrations {
			if sum, ok := done[m.Version]; ok {
				if sum != m.Checksum {
					return fmt.Errorf("migratie %s is gewijzigd nadat hij is uitgevoerd", m.Name)
				}
				continue
			}
			// Elke migratie in een savepoint: bij een fout blijft niets half staan.
			if err := pgx.BeginFunc(ctx, tx, func(sub pgx.Tx) error {
				if _, err := sub.Exec(ctx, m.SQL); err != nil {
					return fmt.Errorf("migratie %s: %w", m.Name, err)
				}
				_, err := sub.Exec(ctx, `INSERT INTO schema_migrations (version, name, checksum) VALUES ($1, $2, $3)`,
					m.Version, m.Name, m.Checksum)
				return err
			}); err != nil {
				return err
			}
			log.Info("migratie uitgevoerd", "migratie", m.Name)
			applied = append(applied, m.Name)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return applied, nil
}
