package live

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/signing"
)

// Options stellen de hub af. Nulwaarden krijgen een standaard (zie withDefaults).
type Options struct {
	// InstanceID onderscheidt deze API-instantie in LISTEN/NOTIFY-berichten.
	InstanceID string
	// HeartbeatInterval: zo vaak meldt een instantie welke apparaten bij haar verbonden zijn.
	HeartbeatInterval time.Duration
	// DeliveryWait: zo lang wacht een opdracht op bevestiging van een andere instantie dat het
	// token via de WebSocket is afgeleverd, voordat het antwoord "relay_nodig" wordt.
	DeliveryWait time.Duration
	// IdleTimeout: een apparaat dat zo lang niets stuurt, wordt afgesloten (protocol: 75 s).
	IdleTimeout time.Duration
	// WriteTimeout per bericht naar een WebSocket.
	WriteTimeout time.Duration
	// OriginPatterns voor de WebSocket van medewerkers (browsers); standaard CORS_ORIGINS.
	OriginPatterns []string
}

func (o Options) withDefaults() Options {
	if o.InstanceID == "" {
		b := make([]byte, 6)
		_, _ = rand.Read(b)
		o.InstanceID = hex.EncodeToString(b)
	}
	if o.HeartbeatInterval <= 0 {
		o.HeartbeatInterval = 30 * time.Second
	}
	if o.DeliveryWait <= 0 {
		o.DeliveryWait = 1500 * time.Millisecond
	}
	if o.IdleTimeout <= 0 {
		o.IdleTimeout = 75 * time.Second
	}
	if o.WriteTimeout <= 0 {
		o.WriteTimeout = 10 * time.Second
	}
	return o
}

// listenSource is wat de Hub nodig heeft voor een eigen LISTEN-verbinding: een verbinding die uit
// de pool wordt gehaald. Alleen *pgxpool.Pool kan dat; een andere db.Pool (bijvoorbeeld een fake)
// hoeft het niet te kunnen.
type listenSource interface {
	Acquire(ctx context.Context) (*pgxpool.Conn, error)
}

// Hub houdt de WebSockets van deze instantie bij: per apparaat één verbinding en per
// organisatie de verbonden medewerkers. Tussen instanties loopt alles via LISTEN/NOTIFY
// (zie bus.go); de berichten daar bevatten alleen id's.
type Hub struct {
	opts     Options
	db       db.Pool
	acquirer listenSource // nil: geen LISTEN-verbinding mogelijk (dan alleen verwerking in dit proces)
	log      *slog.Logger
	now      func() time.Time
	signer   func() signing.Signer

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	ready     chan struct{} // dicht zodra LISTEN actief is (of meteen zonder database)
	readyOnce sync.Once

	mu      sync.Mutex
	devices map[string]*deviceConn             // device_id → verbinding op deze instantie
	staff   map[string]map[*staffConn]struct{} // org_id → verbonden medewerkers
	remote  map[string]remotePresence          // device_id → verbonden bij een andere instantie
	waiters map[string]chan struct{}           // cmd_id → wacht op "afgeleverd"
	closed  bool
}

type remotePresence struct {
	inst  string
	since int64
	until time.Time
}

var (
	hubsMu sync.Mutex
	hubs   = map[*app.Deps]*Hub{}
)

// HubFor geeft de hub die bij deze afhankelijkheden hoort en maakt hem zo nodig aan.
// devices en sync gebruiken hem voor "online" en om nieuwe pakketten te melden.
func HubFor(d *app.Deps) *Hub {
	hubsMu.Lock()
	defer hubsMu.Unlock()
	if h, ok := hubs[d]; ok {
		return h
	}
	h := NewHub(d, Options{OriginPatterns: originHosts(d.Config.CORSOrigins)})
	hubs[d] = h
	return h
}

// Release sluit de hub van d en vergeet hem (voor tests en netjes afsluiten).
func Release(d *app.Deps) {
	hubsMu.Lock()
	h := hubs[d]
	delete(hubs, d)
	hubsMu.Unlock()
	if h != nil {
		h.Close()
	}
}

// NewHub maakt een hub en start (met database) de LISTEN-lus en de hartslag.
func NewHub(d *app.Deps, opts Options) *Hub {
	opts = opts.withDefaults()
	log := d.Log
	if log == nil {
		log = slog.Default()
	}
	now := d.Now
	if now == nil {
		now = time.Now
	}
	ctx, cancel := context.WithCancel(context.Background())
	h := &Hub{
		opts: opts, db: d.DB, log: log.With("onderdeel", "live", "instantie", opts.InstanceID), now: now,
		signer: func() signing.Signer { return d.Signer },
		ctx:    ctx, cancel: cancel,
		ready:   make(chan struct{}),
		devices: map[string]*deviceConn{},
		staff:   map[string]map[*staffConn]struct{}{},
		remote:  map[string]remotePresence{},
		waiters: map[string]chan struct{}{},
	}
	if d.DB != nil {
		h.acquirer, _ = d.DB.(listenSource)
	}
	switch {
	case h.db == nil:
		h.markReady()
	case h.acquirer == nil:
		h.log.Warn("databasetoegang zonder LISTEN-verbinding: live-berichten van andere instanties komen niet binnen")
		h.markReady()
		h.wg.Add(1)
		go h.heartbeat()
	default:
		h.wg.Add(2)
		go h.listen()
		go h.heartbeat()
	}
	return h
}

// Ready is dicht zodra deze instantie berichten van andere instanties ontvangt.
func (h *Hub) Ready() <-chan struct{} { return h.ready }

func (h *Hub) markReady() { h.readyOnce.Do(func() { close(h.ready) }) }

// InstanceID geeft het id van deze instantie.
func (h *Hub) InstanceID() string { return h.opts.InstanceID }

// Close sluit alle verbindingen en stopt de achtergrondtaken.
func (h *Hub) Close() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	devs := make([]*deviceConn, 0, len(h.devices))
	for _, c := range h.devices {
		devs = append(devs, c)
	}
	var subs []*staffConn
	for _, set := range h.staff {
		for s := range set {
			subs = append(subs, s)
		}
	}
	h.mu.Unlock()
	for _, c := range devs {
		c.close(websocket.StatusGoingAway, "server stopt")
	}
	for _, s := range subs {
		s.close(websocket.StatusGoingAway, "server stopt")
	}
	h.cancel()
	h.wg.Wait()
}

// Online meldt of het apparaat nu via een WebSocket verbonden is, bij deze of een andere instantie.
func (h *Hub) Online(deviceID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.devices[deviceID]; ok {
		return true
	}
	p, ok := h.remote[deviceID]
	return ok && h.now().Before(p.until)
}

// LocalDevices geeft de apparaten die bij deze instantie verbonden zijn (gesorteerd).
func (h *Hub) LocalDevices() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]string, 0, len(h.devices))
	for id := range h.devices {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// SettingsAvailable meldt het apparaat (waar het ook verbonden is) dat er een nieuw pakket is.
func (h *Hub) SettingsAvailable(ctx context.Context, orgID, deviceID string, version int64) {
	if err := h.publish(ctx, nil, busMsg{K: kindSettings, OrgID: orgID, DeviceID: deviceID, Version: version}); err != nil {
		h.log.Warn("nieuw pakket melden mislukt", "device_id", deviceID, "fout", err)
	}
}

// Kick sluit de WebSocket van een apparaat, bijvoorbeeld na ontkoppelen.
func (h *Hub) Kick(ctx context.Context, orgID, deviceID string) {
	if err := h.publish(ctx, nil, busMsg{K: kindRevoke, OrgID: orgID, DeviceID: deviceID}); err != nil {
		h.log.Warn("ontkoppelen doorgeven mislukt", "device_id", deviceID, "fout", err)
	}
}

// StatusChanged meldt de medewerkers (op alle instanties) dat de status van een apparaat is bijgewerkt.
func (h *Hub) StatusChanged(ctx context.Context, orgID, deviceID string) {
	if err := h.publish(ctx, nil, busMsg{K: kindStatus, OrgID: orgID, DeviceID: deviceID}); err != nil {
		h.log.Warn("status doorgeven mislukt", "device_id", deviceID, "fout", err)
	}
}

// --- verbindingen -----------------------------------------------------------------------------

type deviceConn struct {
	orgID, deviceID string
	ws              *websocket.Conn
	send            chan []byte
	since           time.Time
	done            chan struct{}
	once            sync.Once
}

func (c *deviceConn) close(code websocket.StatusCode, reason string) {
	c.once.Do(func() {
		close(c.done)
		// Close wacht op het antwoord van de andere kant; niet blokkeren.
		go func() { _ = c.ws.Close(code, reason) }()
	})
}

// enqueue zet een bericht in de wachtrij; een apparaat dat niet bijhoudt, wordt afgesloten.
func (c *deviceConn) enqueue(msg []byte) bool {
	select {
	case <-c.done:
		return false
	default:
	}
	select {
	case c.send <- msg:
		return true
	default:
		c.close(websocket.StatusPolicyViolation, "te traag")
		return false
	}
}

type staffConn struct {
	orgID    string
	deviceID string // leeg = alle apparaten van de organisatie
	ws       *websocket.Conn
	send     chan []byte
	done     chan struct{}
	once     sync.Once
}

func (s *staffConn) close(code websocket.StatusCode, reason string) {
	s.once.Do(func() {
		close(s.done)
		go func() { _ = s.ws.Close(code, reason) }()
	})
}

func (s *staffConn) enqueue(msg []byte) {
	select {
	case <-s.done:
		return
	default:
	}
	select {
	case s.send <- msg:
	default:
		s.close(websocket.StatusPolicyViolation, "te traag")
	}
}

func (s *staffConn) wants(deviceID string) bool { return s.deviceID == "" || s.deviceID == deviceID }

// addDevice registreert een verbinding; een oudere verbinding van hetzelfde apparaat op deze
// instantie wordt gesloten (het apparaat is opnieuw verbonden).
func (h *Hub) addDevice(c *deviceConn) bool {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return false
	}
	old := h.devices[c.deviceID]
	h.devices[c.deviceID] = c
	delete(h.remote, c.deviceID)
	h.mu.Unlock()
	if old != nil {
		old.close(websocket.StatusCode(4000), "vervangen door een nieuwe verbinding")
	}
	online := true
	_ = h.publish(h.ctx, nil, busMsg{K: kindPresence, Inst: h.opts.InstanceID, OrgID: c.orgID, DeviceID: c.deviceID,
		Online: &online, Since: c.since.UnixNano()})
	return true
}

func (h *Hub) removeDevice(c *deviceConn) {
	h.mu.Lock()
	cur, ok := h.devices[c.deviceID]
	if ok && cur == c {
		delete(h.devices, c.deviceID)
	}
	closed := h.closed
	h.mu.Unlock()
	if ok && cur == c && !closed {
		online := false
		_ = h.publish(h.ctx, nil, busMsg{K: kindPresence, Inst: h.opts.InstanceID, OrgID: c.orgID, DeviceID: c.deviceID,
			Online: &online, Since: c.since.UnixNano()})
	}
}

func (h *Hub) localDevice(deviceID string) *deviceConn {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.devices[deviceID]
}

func (h *Hub) addStaff(s *staffConn) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return false
	}
	set := h.staff[s.orgID]
	if set == nil {
		set = map[*staffConn]struct{}{}
		h.staff[s.orgID] = set
	}
	set[s] = struct{}{}
	return true
}

func (h *Hub) removeStaff(s *staffConn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if set := h.staff[s.orgID]; set != nil {
		delete(set, s)
		if len(set) == 0 {
			delete(h.staff, s.orgID)
		}
	}
}

// staffFor geeft de medewerkers van een organisatie die dit apparaat volgen.
func (h *Hub) staffFor(orgID, deviceID string) []*staffConn {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []*staffConn
	for s := range h.staff[orgID] {
		if s.wants(deviceID) {
			out = append(out, s)
		}
	}
	return out
}

func (h *Hub) waitFor(cmdID string) chan struct{} {
	ch := make(chan struct{})
	h.mu.Lock()
	h.waiters[cmdID] = ch
	h.mu.Unlock()
	return ch
}

func (h *Hub) stopWaiting(cmdID string) {
	h.mu.Lock()
	delete(h.waiters, cmdID)
	h.mu.Unlock()
}

func (h *Hub) delivered(cmdID string) {
	h.mu.Lock()
	ch := h.waiters[cmdID]
	delete(h.waiters, cmdID)
	h.mu.Unlock()
	if ch != nil {
		close(ch)
	}
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}
