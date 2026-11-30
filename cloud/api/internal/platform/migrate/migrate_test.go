package migrate_test

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/migrate"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/testdb"
	"github.com/Rik-Stokmans/slingbag/cloud/api/migrations"
)

func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }

var quiet = slog.New(slog.DiscardHandler)

func TestLoadValidatesNames(t *testing.T) {
	if _, err := migrate.Load(fstest.MapFS{"1_x.sql": {Data: []byte("SELECT 1")}}); err == nil {
		t.Fatal("verkeerde naam moet falen")
	}
	if _, err := migrate.Load(fstest.MapFS{"0001_a.sql": {}, "0001_b.sql": {}}); err == nil {
		t.Fatal("dubbel nummer moet falen")
	}
	list, err := migrate.Load(fstest.MapFS{"0002_b.sql": {}, "0001_a.sql": {}, "README.md": {}})
	if err != nil || len(list) != 2 || list[0].Version != "0001" {
		t.Fatalf("%+v %v", list, err)
	}
	real, err := migrate.Load(migrations.FS)
	if err != nil || len(real) == 0 || real[0].Name != "0001_schema.sql" {
		t.Fatalf("ingebedde migraties: %+v %v", real, err)
	}
}

func TestUpIsIdempotentAndDetectsChanges(t *testing.T) {
	d := testdb.New(t) // heeft de echte migraties al uitgevoerd
	ctx := context.Background()
	applied, err := migrate.Up(ctx, d.Admin, migrations.FS, quiet)
	if err != nil || len(applied) != 0 {
		t.Fatalf("tweede keer: %v %v", applied, err)
	}

	extra := fstest.MapFS{}
	real, _ := migrate.Load(migrations.FS)
	for _, m := range real {
		extra[m.Name] = &fstest.MapFile{Data: []byte(m.SQL)}
	}
	extra["9999_test.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE migrate_probe (id int)")}
	applied, err = migrate.Up(ctx, d.Admin, extra, quiet)
	if err != nil || len(applied) != 1 || applied[0] != "9999_test.sql" {
		t.Fatalf("nieuwe migratie: %v %v", applied, err)
	}

	extra["9999_test.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE migrate_probe (id bigint)")}
	if _, err := migrate.Up(ctx, d.Admin, extra, quiet); err == nil || !strings.Contains(err.Error(), "gewijzigd") {
		t.Fatalf("gewijzigde migratie moet falen: %v", err)
	}

	// Een kapotte migratie laat niets half achter.
	broken := fstest.MapFS{
		"0001_schema.sql": extra["0001_schema.sql"],
		"9999_test.sql":   &fstest.MapFile{Data: []byte("CREATE TABLE migrate_probe (id int)")},
		"9998_a.sql":      &fstest.MapFile{Data: []byte("CREATE TABLE half_klaar (id int); SELECT kapot(")},
	}
	if _, err := migrate.Up(ctx, d.Admin, broken, quiet); err == nil {
		t.Fatal("kapotte migratie moet falen")
	}
	var exists bool
	if err := d.Admin.QueryRow(ctx, `SELECT to_regclass('half_klaar') IS NOT NULL`).Scan(&exists); err != nil || exists {
		t.Fatalf("half uitgevoerde migratie bleef staan: %v %v", exists, err)
	}
}
