// Package testdb start voor tests een wegwerp-PostgreSQL (initdb + pg_ctl, geen Docker),
// voert de migraties uit en geeft per test een eigen, verse database.
//
// Gebruik in een testpakket:
//
//	func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }
//
//	func TestIets(t *testing.T) {
//		d := testdb.New(t)          // slaat over als PostgreSQL ontbreekt
//		// d.App:   pool als app-rol (onder RLS) — gebruik deze voor domeincode
//		// d.Admin: pool als eigenaar (zonder RLS) — alleen voor testopbouw en controles
//	}
//
// Per testproces draait één cluster; Main stopt hem na afloop. De binaries worden gezocht via
// PG_BIN, PATH en bekende mappen (/opt/homebrew/bin, /usr/local/bin, /usr/lib/postgresql/*/bin).
// Zet TESTDB_REQUIRED=1 om te falen in plaats van over te slaan als ze ontbreken (CI).
// De cluster staat in een tijdelijke map onder TMPDIR en luistert alleen op 127.0.0.1.
//
// Met TESTDB_URL (bijvoorbeeld postgres://postgres@localhost:5432/postgres?sslmode=disable) gebruiken
// de tests een bestaande server, zoals een servicecontainer in CI, in plaats van zelf een cluster te
// starten. De gebruiker moet superuser zijn en de app-rol moet zonder wachtwoord kunnen inloggen
// (trust); elke test krijgt daar ook een eigen database die na afloop verdwijnt.
package testdb

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/migrate"
	"github.com/Rik-Stokmans/slingbag/cloud/api/migrations"
)

// AppLoginRole is de inlogrol van de API in tests; lid van slingbag_app.
const AppLoginRole = "slingbag_api"

// DB is een verse database voor één test.
type DB struct {
	Name     string
	AdminURL string
	AppURL   string
	Admin    *pgxpool.Pool // eigenaar van het schema: RLS geldt niet
	App      *pgxpool.Pool // app-rol: RLS geldt
}

type cluster struct {
	dir     string
	binDir  string
	port    int
	baseURL string
	err     error
	skip    string
}

var (
	mainCalled atomic.Bool
	startOnce  sync.Once
	shared     *cluster
	counter    atomic.Int64
	roleOnce   sync.Mutex
)

// Main draait de tests en stopt daarna de cluster. Roep aan vanuit TestMain.
func Main(m *testing.M) int {
	mainCalled.Store(true)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	go func() {
		if _, ok := <-sig; ok {
			stopShared()
			os.Exit(130)
		}
	}()
	code := m.Run()
	signal.Stop(sig)
	close(sig)
	stopShared()
	return code
}

func stopShared() {
	if shared != nil && shared.dir != "" {
		shared.stop()
	}
}

// Available meldt of de PostgreSQL-binaries te vinden zijn.
func Available() bool {
	_, err := findBinDir()
	return err == nil
}

func findBinDir() (string, error) {
	has := func(dir string) bool {
		for _, b := range []string{"initdb", "pg_ctl", "postgres"} {
			if fi, err := os.Stat(filepath.Join(dir, b)); err != nil || fi.IsDir() {
				return false
			}
		}
		return true
	}
	if dir := os.Getenv("PG_BIN"); dir != "" {
		if has(dir) {
			return dir, nil
		}
		return "", fmt.Errorf("PG_BIN=%s bevat geen initdb/pg_ctl/postgres", dir)
	}
	if p, err := exec.LookPath("pg_ctl"); err == nil && has(filepath.Dir(p)) {
		return filepath.Dir(p), nil
	}
	candidates := []string{"/opt/homebrew/bin", "/usr/local/bin"}
	if matches, _ := filepath.Glob("/usr/lib/postgresql/*/bin"); len(matches) > 0 {
		candidates = append(candidates, matches...)
	}
	if matches, _ := filepath.Glob("/opt/homebrew/opt/postgresql@*/bin"); len(matches) > 0 {
		candidates = append(candidates, matches...)
	}
	for _, dir := range candidates {
		if has(dir) {
			return dir, nil
		}
	}
	return "", errors.New("PostgreSQL-binaries (initdb, pg_ctl, postgres) niet gevonden")
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

func start() *cluster {
	c := &cluster{}
	if external := os.Getenv("TESTDB_URL"); external != "" {
		u, err := url.Parse(external)
		if err != nil || u.Host == "" {
			c.err = fmt.Errorf("TESTDB_URL is geen geldige postgres-URL")
			return c
		}
		c.baseURL = (&url.URL{Scheme: u.Scheme, User: u.User, Host: u.Host}).String()
		return c
	}
	bin, err := findBinDir()
	if err != nil {
		c.skip = err.Error()
		return c
	}
	c.binDir = bin
	dir, err := os.MkdirTemp("", "slingbag-testdb-")
	if err != nil {
		c.err = err
		return c
	}
	c.dir = dir
	data := filepath.Join(dir, "data")
	out, err := exec.Command(filepath.Join(bin, "initdb"), "-D", data, "-U", "postgres", "-A", "trust",
		"-E", "UTF8", "--locale=C", "--no-sync").CombinedOutput()
	if err != nil {
		c.err = fmt.Errorf("initdb mislukt: %v\n%s", err, out)
		_ = os.RemoveAll(dir)
		c.dir = ""
		return c
	}
	for attempt := 0; attempt < 5; attempt++ {
		port, err := freePort()
		if err != nil {
			c.err = err
			break
		}
		opts := fmt.Sprintf("-p %d -c listen_addresses=127.0.0.1 -c unix_socket_directories='' "+
			"-c fsync=off -c synchronous_commit=off -c full_page_writes=off -c max_connections=200", port)
		out, err = exec.Command(filepath.Join(bin, "pg_ctl"), "-D", data, "-l", filepath.Join(dir, "postgres.log"),
			"-o", opts, "-w", "-t", "60", "start").CombinedOutput()
		if err == nil {
			c.port = port
			c.baseURL = fmt.Sprintf("postgres://postgres@127.0.0.1:%d", port)
			c.err = nil
			return c
		}
		c.err = fmt.Errorf("pg_ctl start mislukt: %v\n%s", err, out)
	}
	_ = os.RemoveAll(dir)
	c.dir = ""
	return c
}

func (c *cluster) stop() {
	_ = exec.Command(filepath.Join(c.binDir, "pg_ctl"), "-D", filepath.Join(c.dir, "data"),
		"-m", "immediate", "-w", "-t", "30", "stop").Run()
	_ = os.RemoveAll(c.dir)
	c.dir = ""
}

func (c *cluster) url(db, user string) string {
	u, _ := url.Parse(c.baseURL)
	if u.User == nil || u.User.Username() != user {
		u.User = url.User(user) // andere gebruiker: zonder wachtwoord (trust)
	}
	u.Path = "/" + db
	q := u.Query()
	q.Set("sslmode", "disable")
	u.RawQuery = q.Encode()
	return u.String()
}

// New geeft een verse, gemigreerde database. Slaat de test over als PostgreSQL ontbreekt.
func New(t testing.TB) *DB {
	t.Helper()
	if !mainCalled.Load() {
		t.Fatal("testdb: roep testdb.Main aan in TestMain, anders blijft de cluster draaien")
	}
	startOnce.Do(func() { shared = start() })
	if shared.skip != "" {
		if os.Getenv("TESTDB_REQUIRED") == "1" {
			t.Fatalf("testdb: %s", shared.skip)
		}
		t.Skipf("testdb: %s; databasetest overgeslagen", shared.skip)
	}
	if shared.err != nil {
		t.Fatalf("testdb: %v", shared.err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	// Met een gedeelde server (TESTDB_URL) draaien meer testprocessen tegelijk: het proces-id
	// houdt de namen uniek.
	name := "t" + strconv.FormatInt(time.Now().UnixNano()%1e9, 36) + "_" + strconv.Itoa(os.Getpid()) + "_" +
		strconv.FormatInt(counter.Add(1), 10)
	root, err := pgxpool.New(ctx, shared.url("postgres", "postgres"))
	if err != nil {
		t.Fatalf("testdb: verbinden: %v", err)
	}
	defer root.Close()
	if _, err := root.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("testdb: database maken: %v", err)
	}

	d := &DB{Name: name, AdminURL: shared.url(name, "postgres"), AppURL: shared.url(name, AppLoginRole)}
	if d.Admin, err = pgxpool.New(ctx, d.AdminURL); err != nil {
		t.Fatalf("testdb: %v", err)
	}
	t.Cleanup(func() {
		if d.App != nil {
			d.App.Close()
		}
		d.Admin.Close()
		cctx, ccancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer ccancel()
		if p, err := pgxpool.New(cctx, shared.url("postgres", "postgres")); err == nil {
			_, _ = p.Exec(cctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
			p.Close()
		}
	})
	if _, err := migrate.Up(ctx, d.Admin, migrations.FS, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("testdb: migreren: %v", err)
	}
	// De inlogrol is clusterbreed; maak hem één keer aan (na de eerste migratie bestaat slingbag_app).
	roleOnce.Lock()
	_, err = d.Admin.Exec(ctx, `DO $$ BEGIN
		IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '`+AppLoginRole+`') THEN
			CREATE ROLE `+AppLoginRole+` LOGIN NOSUPERUSER NOBYPASSRLS IN ROLE slingbag_app;
		END IF; END $$`)
	roleOnce.Unlock()
	if err != nil && !isDuplicateRole(err) {
		t.Fatalf("testdb: inlogrol maken: %v", err)
	}
	if d.App, err = pgxpool.New(ctx, d.AppURL); err != nil {
		t.Fatalf("testdb: %v", err)
	}
	if err := d.App.Ping(ctx); err != nil {
		t.Fatalf("testdb: app-rol kan niet verbinden: %v", err)
	}
	return d
}

// isDuplicateRole: een ander testproces maakte de rol net tegelijk aan (alleen met TESTDB_URL).
func isDuplicateRole(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "42710") || (strings.Contains(msg, "23505") && strings.Contains(msg, "pg_authid"))
}

// LogTail geeft het einde van het PostgreSQL-log, handig bij een onverwachte fout.
func LogTail() string {
	if shared == nil || shared.dir == "" {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(shared.dir, "postgres.log"))
	if err != nil {
		return ""
	}
	lines := strings.Split(string(b), "\n")
	if len(lines) > 40 {
		lines = lines[len(lines)-40:]
	}
	return strings.Join(lines, "\n")
}
