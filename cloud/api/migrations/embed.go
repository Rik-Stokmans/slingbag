// Package migrations bevat de SQL-migraties, ingebed in de binary.
//
// Regels: bestanden heten NNNN_naam.sql, worden op volgorde één keer uitgevoerd (samen in één
// transactie, met per bestand een savepoint) en worden na een merge nooit meer gewijzigd. Een wijziging is een nieuw bestand.
package migrations

import "embed"

// FS bevat alle *.sql-bestanden in deze map.
//
//go:embed *.sql
var FS embed.FS
