package live_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/devices"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/devices/devicestest"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/live"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/testdb"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/signing"
)

func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }

func wsURL(env *devicestest.Env, path string) string {
	return "ws" + strings.TrimPrefix(env.Server.URL, "http") + path
}

func dialDevice(t *testing.T, env *devicestest.Env, token string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, wsURL(env, "/v1/device/ws"), &websocket.DialOptions{
		HTTPHeader:   http.Header{"Authorization": {"Bearer " + token}},
		Subprotocols: []string{live.Subprotocol},
	})
	if err != nil {
		t.Fatalf("websocket van apparaat: %v", err)
	}
	t.Cleanup(func() { _ = c.CloseNow() })
	return c
}

func dialStaff(t *testing.T, env *devicestest.Env, token, query string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, wsURL(env, "/v1/live/ws"+query), &websocket.DialOptions{
		Subprotocols: []string{live.Subprotocol, "bearer." + token},
	})
	if err != nil {
		t.Fatalf("websocket van medewerker: %v", err)
	}
	if c.Subprotocol() != live.Subprotocol {
		t.Fatalf("subprotocol %q", c.Subprotocol())
	}
	t.Cleanup(func() { _ = c.CloseNow() })
	return c
}

type msg map[string]json.RawMessage

func (m msg) str(k string) string {
	var s string
	_ = json.Unmarshal(m[k], &s)
	return s
}

// read leest berichten tot er een van soort want komt.
func read(t *testing.T, c *websocket.Conn, want string) msg {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		_, data, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("wachten op %q: %v", want, err)
		}
		var m msg
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatalf("geen JSON: %s", data)
		}
		if m.str("t") == want {
			return m
		}
	}
}

func send(t *testing.T, c *websocket.Conn, v any) {
	t.Helper()
	raw, _ := json.Marshal(v)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Write(ctx, websocket.MessageText, raw); err != nil {
		t.Fatal(err)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("time-out: %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// sendReport stuurt een door het apparaat ondertekend rapport over de WebSocket.
func sendReport(t *testing.T, c *websocket.Conn, dev devicestest.Device, kind string, body any) {
	t.Helper()
	send(t, c, map[string]any{"t": "report", "report": json.RawMessage(dev.Report(t, kind, body))})
}

func status(toestand string) map[string]any {
	return map[string]any{"t": "status", "ts": "2026-11-30T10:31:02+01:00", "toestand": toestand, "activiteit": "koffie",
		"stap": 2, "stappen": 4, "sessie": "s-8f2a", "profiel": "standaard", "volume": 60, "lamp": "aan", "fout": nil,
		"hulp_fase": nil, "speaker_verbonden": true, "software": "0.6.1", "settings_version": 1, "waarschuwingen": []string{},
		"onbekend_veld": "wordt genegeerd"}
}

func TestCommandRoundTrip(t *testing.T) {
	env := devicestest.New(t)
	org := devicestest.SeedOrg(t, env.DB, "linde")
	dev := env.Pair(t, org, devicestest.NewDeviceKey(t))
	begeleider := env.Token(t, org, "begeleider")

	pi := dialDevice(t, env, dev.Token)
	sendReport(t, pi, dev, signing.ReportStatus, status("rust"))
	waitFor(t, "apparaat online", func() bool { return env.Hub().Online(dev.ID) })
	send(t, pi, map[string]any{"t": "ping", "ts": "2026-11-30T10:31:00+01:00"})
	read(t, pi, "pong")

	staff := dialStaff(t, env, env.Token(t, org, "alleen_lezen"), "")
	first := read(t, staff, "device_status")
	if first.str("device_id") != dev.ID || string(first["online"]) != "true" {
		t.Fatalf("beginstatus: %v", first)
	}

	// Een status zonder handtekening wordt geweigerd (en niet bewaard).
	send(t, pi, status("afronden"))
	if m := read(t, pi, "fout"); !strings.Contains(m.str("message"), "ondertekend") {
		t.Fatalf("melding bij onondertekende status: %v", m)
	}

	// Status van de Pi komt bij de medewerker; onbekende velden worden niet bewaard.
	sendReport(t, pi, dev, signing.ReportStatus, status("begeleiding"))
	for {
		m := read(t, staff, "device_status")
		var st live.DeviceStatus
		_ = json.Unmarshal(m["status"], &st)
		if st.Toestand == "begeleiding" {
			if strings.Contains(string(m["status"]), "onbekend_veld") {
				t.Fatal("onbekend veld is bewaard")
			}
			break
		}
	}

	// Opdracht geven: gaat via de WebSocket.
	var issued live.Issued
	env.Do(t, "POST", "/v1/devices/"+dev.ID+"/commands", begeleider,
		map[string]any{"command": "volume", "args": map[string]any{"stap": -10}}).Expect(t, http.StatusCreated).JSON(t, &issued)
	if issued.Delivery != live.DeliveryWebSocket {
		t.Fatalf("bezorging %q", issued.Delivery)
	}
	cmd := read(t, pi, "command")
	tok, err := signing.VerifyCommand(env.Deps.Keys, cmd["command"], dev.ID, time.Now())
	if err != nil || tok.CmdID != issued.Token.CmdID || tok.Command != "volume" || string(tok.Args) != `{"stap":-10}` {
		t.Fatalf("opdrachttoken op de Pi: %v %+v", err, tok)
	}
	if exp, _ := signing.ParseTime(tok.ExpiresAt); time.Until(exp) > 61*time.Second {
		t.Fatalf("token te lang geldig: %s", tok.ExpiresAt)
	}

	// Een bevestiging zonder handtekening telt niet.
	send(t, pi, map[string]any{"t": "ack", "cmd_id": tok.CmdID, "result": "fout"})
	read(t, pi, "fout")
	// Ondertekend met een andere sleutel ook niet.
	other := dev
	other.Key = devicestest.NewDeviceKey(t)
	sendReport(t, pi, other, signing.ReportCommandAck, map[string]any{"cmd_id": tok.CmdID, "result": "fout"})
	if m := read(t, pi, "fout"); !strings.Contains(m.str("message"), "handtekening") {
		t.Fatalf("melding bij verkeerde sleutel: %v", m)
	}
	// De Pi bevestigt; de medewerker krijgt het resultaat.
	sendReport(t, pi, dev, signing.ReportCommandAck, map[string]any{"cmd_id": tok.CmdID, "result": "ok", "message": "Volume 50"})
	res := read(t, staff, "command_result")
	if res.str("cmd_id") != tok.CmdID || res.str("result") != "ok" || res.str("message") != "Volume 50" {
		t.Fatalf("resultaat: %v", res)
	}

	var list struct{ Items []live.CommandRecord }
	env.Do(t, "GET", "/v1/devices/"+dev.ID+"/commands", env.Token(t, org, "alleen_lezen"), nil).Expect(t, http.StatusOK).JSON(t, &list)
	c := list.Items[0]
	if len(list.Items) != 1 || c.Result == nil || *c.Result != "ok" || c.DeliveredVia == nil || *c.DeliveredVia != "websocket" ||
		c.AckedAt == nil || c.IssuedBy == nil || *c.IssuedBy != org.Users["begeleider"] {
		t.Fatalf("opdrachten: %+v", list.Items)
	}

	var rec live.StatusRecord
	env.Do(t, "GET", "/v1/devices/"+dev.ID+"/status", begeleider, nil).Expect(t, http.StatusOK).JSON(t, &rec)
	var st live.DeviceStatus
	_ = json.Unmarshal(rec.Status, &st)
	if !rec.Online || rec.LastSeenVia == nil || *rec.LastSeenVia != "direct" || st.Toestand != "begeleiding" || st.Software != "0.6.1" {
		t.Fatalf("status: %+v %+v", rec, st)
	}
	var d devices.Device
	env.Do(t, "GET", "/v1/devices/"+dev.ID, begeleider, nil).Expect(t, http.StatusOK).JSON(t, &d)
	if !d.Online || d.SoftwareVersion == nil || *d.SoftwareVersion != "0.6.1" {
		t.Fatalf("apparaat: %+v", d)
	}

	// Na het sluiten is het apparaat offline en krijgt de medewerker dat te horen.
	_ = pi.Close(websocket.StatusNormalClosure, "")
	waitFor(t, "apparaat offline", func() bool { return !env.Hub().Online(dev.ID) })
	for {
		m := read(t, staff, "device_status")
		if string(m["online"]) == "false" {
			break
		}
	}
}

func TestCommandViaRelay(t *testing.T) {
	env := devicestest.New(t)
	org := devicestest.SeedOrg(t, env.DB, "linde")
	dev := env.Pair(t, org, devicestest.NewDeviceKey(t))
	begeleider := env.Token(t, org, "begeleider")

	// Niet verbonden: de telefoon moet het token via bluetooth doorgeven.
	var issued live.Issued
	r := env.Do(t, "POST", "/v1/devices/"+dev.ID+"/commands", begeleider,
		map[string]any{"command": "hulp_begeleider", "args": map[string]any{"soort": "voorgedaan"}}).Expect(t, http.StatusCreated)
	r.JSON(t, &issued)
	if issued.Delivery != live.DeliveryRelay {
		t.Fatalf("bezorging %q", issued.Delivery)
	}
	var raw struct{ Token json.RawMessage }
	r.JSON(t, &raw)
	if _, err := signing.VerifyCommand(env.Deps.Keys, raw.Token, dev.ID, time.Now()); err != nil {
		t.Fatalf("token voor relay: %v", err)
	}

	ack := map[string]any{"cmd_id": issued.Token.CmdID, "result": "ok"}
	acks := "/v1/relay/devices/" + dev.ID + "/command-acks"
	// Zonder handtekening van het apparaat: geweigerd (de telefoon kan niets verzinnen).
	env.Do(t, "POST", acks, begeleider, ack).Expect(t, http.StatusBadRequest)
	// Alleen-lezen mag niets doorgeven.
	env.Do(t, "POST", acks, env.Token(t, org, "alleen_lezen"), dev.Report(t, signing.ReportCommandAck, ack)).Expect(t, http.StatusForbidden)
	// Door de telefoon aangepast: handtekening klopt niet.
	tampered := strings.Replace(string(dev.Report(t, signing.ReportCommandAck, ack)), `"result":"ok"`, `"result":"fout"`, 1)
	env.Do(t, "POST", acks, begeleider, tampered).Expect(t, http.StatusBadRequest)
	// Een status-rapport op de route voor bevestigingen telt niet.
	env.Do(t, "POST", acks, begeleider, dev.Report(t, signing.ReportStatus, ack)).Expect(t, http.StatusBadRequest)
	env.Do(t, "POST", acks, begeleider, dev.Report(t, signing.ReportCommandAck, ack)).Expect(t, http.StatusNoContent)
	// Ook in een envelop {"t":"ack","report":{…}} (zoals de bluetooth-notify).
	env.Do(t, "POST", acks, begeleider, map[string]any{"t": "ack",
		"report":                       json.RawMessage(dev.Report(t, signing.ReportCommandAck, map[string]any{"cmd_id": issued.Token.CmdID, "result": "fout"}))}).
		Expect(t, http.StatusNoContent) // tweede bevestiging telt niet
	env.Do(t, "POST", acks, begeleider,
		dev.Report(t, signing.ReportCommandAck, map[string]any{"cmd_id": "11111111-2222-4333-8444-555555555555", "result": "ok"})).Expect(t, http.StatusNotFound)
	env.Do(t, "POST", acks, begeleider, dev.Report(t, signing.ReportCommandAck, map[string]any{"cmd_id": issued.Token.CmdID, "result": "prima"})).
		Expect(t, http.StatusUnprocessableEntity)
	var list struct{ Items []live.CommandRecord }
	env.Do(t, "GET", "/v1/devices/"+dev.ID+"/commands", begeleider, nil).Expect(t, http.StatusOK).JSON(t, &list)
	if c := list.Items[0]; c.Result == nil || *c.Result != "ok" || c.DeliveredVia == nil || *c.DeliveredVia != "relay" {
		t.Fatalf("na relay: %+v", c)
	}

	// Status via de telefoon: alleen ondertekend, en een oudere status overschrijft geen nieuwere.
	statusPath := "/v1/relay/devices/" + dev.ID + "/status"
	env.Do(t, "POST", statusPath, begeleider, status("pauze")).Expect(t, http.StatusBadRequest)
	env.Do(t, "POST", statusPath, env.Token(t, org, "alleen_lezen"), dev.Report(t, signing.ReportStatus, status("pauze"))).Expect(t, http.StatusForbidden)
	old := dev.ReportAt(t, signing.ReportStatus, status("rust"), time.Now().Add(-time.Hour))
	env.Do(t, "POST", statusPath, begeleider, dev.Report(t, signing.ReportStatus, status("pauze"))).Expect(t, http.StatusNoContent)
	env.Do(t, "POST", statusPath, begeleider, old).Expect(t, http.StatusConflict)
	bad := status("slapen")
	env.Do(t, "POST", statusPath, begeleider, dev.Report(t, signing.ReportStatus, bad)).Expect(t, http.StatusUnprocessableEntity)
	var rec live.StatusRecord
	env.Do(t, "GET", "/v1/devices/"+dev.ID+"/status", begeleider, nil).Expect(t, http.StatusOK).JSON(t, &rec)
	if rec.Online || rec.LastSeenVia == nil || *rec.LastSeenVia != "relay" || !strings.Contains(string(rec.Status), `"pauze"`) {
		t.Fatalf("status via relay: %+v", rec)
	}

	// Een opdracht terwijl de Pi weg is, komt alsnog aan als hij binnen de geldigheid verbindt.
	env.Do(t, "POST", "/v1/devices/"+dev.ID+"/commands", begeleider, map[string]any{"command": "stop"}).Expect(t, http.StatusCreated).JSON(t, &issued)
	pi := dialDevice(t, env, dev.Token)
	cmd := read(t, pi, "command")
	if tok, err := signing.VerifyCommand(env.Deps.Keys, cmd["command"], dev.ID, time.Now()); err != nil || tok.CmdID != issued.Token.CmdID || string(tok.Args) != "{}" {
		t.Fatalf("uitgestelde opdracht: %v %+v", err, tok)
	}
}

func TestCommandValidation(t *testing.T) {
	env := devicestest.New(t)
	org := devicestest.SeedOrg(t, env.DB, "linde")
	dev := env.Pair(t, org, devicestest.NewDeviceKey(t))
	admin := env.Token(t, org, "admin")
	path := "/v1/devices/" + dev.ID + "/commands"

	for _, body := range []string{
		`{"command":"volume","args":{"volume":50,"stap":5}}`,
		`{"command":"volume","args":{}}`,
		`{"command":"volume","args":{"volume":101}}`,
		`{"command":"volume","args":{"stap":-101}}`,
		`{"command":"volume","args":{"volume":"hard"}}`,
		`{"command":"hulp_begeleider","args":{"soort":"geholpen"}}`,
		`{"command":"profiel","args":{"profiel":"Rustig!"}}`,
		`{"command":"uitnodigen","args":{"activiteit":""}}`,
		`{"command":"uitnodigen","args":{"activiteit":"koffie","extra":1}}`,
		`{"command":"stop","args":{"nu":true}}`,
		`{"command":"herstart"}`,
	} {
		env.Do(t, "POST", path, admin, body).Expect(t, http.StatusUnprocessableEntity)
	}
	for _, body := range []string{
		`{"command":"volume","args":{"volume":0}}`,
		`{"command":"profiel","args":{"profiel":"rustig"}}`,
		`{"command":"uitnodigen","args":{"activiteit":"koffie"}}`,
		`{"command":"stop","args":{}}`,
	} {
		env.Do(t, "POST", path, admin, body).Expect(t, http.StatusCreated)
	}
	env.Do(t, "POST", path, env.Token(t, org, "alleen_lezen"), `{"command":"stop"}`).Expect(t, http.StatusForbidden)
	env.Do(t, "POST", "/v1/devices/11111111-2222-4333-8444-555555555555/commands", admin, `{"command":"stop"}`).Expect(t, http.StatusNotFound)
	env.Do(t, "POST", "/v1/devices/"+dev.ID+"/revoke", admin, nil).Expect(t, http.StatusOK)
	env.Do(t, "POST", path, admin, `{"command":"stop"}`).Expect(t, http.StatusConflict)
}

func TestRevokeClosesWebSocket(t *testing.T) {
	env := devicestest.New(t)
	org := devicestest.SeedOrg(t, env.DB, "linde")
	dev := env.Pair(t, org, devicestest.NewDeviceKey(t))
	pi := dialDevice(t, env, dev.Token)
	waitFor(t, "apparaat online", func() bool { return env.Hub().Online(dev.ID) })
	env.Do(t, "POST", "/v1/devices/"+dev.ID+"/revoke", env.Token(t, org, "admin"), nil).Expect(t, http.StatusOK)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, err := pi.Read(ctx)
	if websocket.CloseStatus(err) != 4003 {
		t.Fatalf("verwacht sluiten met 4003, kreeg %v", err)
	}
	// Opnieuw verbinden met het oude token lukt niet meer.
	_, resp, err := websocket.Dial(ctx, wsURL(env, "/v1/device/ws"), &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + dev.Token}}, Subprotocols: []string{live.Subprotocol}})
	if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("verbinden na ontkoppelen: %v", err)
	}
}

// Twee API-instanties op één database: de opdracht wordt gegeven bij instantie A, de
// WebSocket van de Pi staat bij instantie B. LISTEN/NOTIFY brengt hem toch aan.
func TestCrossInstanceDelivery(t *testing.T) {
	a := devicestest.New(t)
	b := devicestest.NewOn(t, a.DB)
	org := devicestest.SeedOrg(t, a.DB, "linde")
	dev := a.Pair(t, org, devicestest.NewDeviceKey(t))
	begeleider := a.Token(t, org, "begeleider")
	a.Do(t, "GET", "/v1/device/settings", dev.Token, nil).Expect(t, http.StatusOK)

	staffA := dialStaff(t, a, a.Token(t, org, "alleen_lezen"), "?device_id="+dev.ID)
	read(t, staffA, "device_status")

	pi := dialDevice(t, b, dev.Token)
	waitFor(t, "A ziet het apparaat online bij B", func() bool { return a.Hub().Online(dev.ID) })
	if len(a.Hub().LocalDevices()) != 0 || len(b.Hub().LocalDevices()) != 1 {
		t.Fatal("de verbinding hoort alleen bij B te staan")
	}
	var d devices.Device
	a.Do(t, "GET", "/v1/devices/"+dev.ID, begeleider, nil).Expect(t, http.StatusOK).JSON(t, &d)
	if !d.Online {
		t.Fatal("de apparatenlijst van A ziet het apparaat niet online")
	}

	var issued live.Issued
	a.Do(t, "POST", "/v1/devices/"+dev.ID+"/commands", begeleider,
		map[string]any{"command": "uitnodigen", "args": map[string]any{"activiteit": "koffie"}}).Expect(t, http.StatusCreated).JSON(t, &issued)
	if issued.Delivery != live.DeliveryWebSocket {
		t.Fatalf("bezorging %q, verwacht websocket via instantie B", issued.Delivery)
	}
	cmd := read(t, pi, "command")
	tok, err := signing.VerifyCommand(a.Deps.Keys, cmd["command"], dev.ID, time.Now())
	if err != nil || tok.CmdID != issued.Token.CmdID || tok.Signature != issued.Token.Signature {
		t.Fatalf("token via B wijkt af van het token van A: %v", err)
	}
	sendReport(t, pi, dev, signing.ReportCommandAck, map[string]any{"cmd_id": tok.CmdID, "result": "geweigerd", "message": "Er loopt al een activiteit."})
	if res := read(t, staffA, "command_result"); res.str("result") != "geweigerd" {
		t.Fatalf("resultaat bij A: %v", res)
	}
	sendReport(t, pi, dev, signing.ReportStatus, status("uitnodiging"))
	for {
		m := read(t, staffA, "device_status")
		if strings.Contains(string(m["status"]), `"uitnodiging"`) {
			break
		}
	}

	// Nieuw pakket bij A: de Pi bij B krijgt settings_available.
	if _, err := a.DB.Admin.Exec(context.Background(), `UPDATE clients SET volume = 30 WHERE id = $1`, org.Client); err != nil {
		t.Fatal(err)
	}
	a.Do(t, "POST", "/v1/devices/"+dev.ID+"/settings", begeleider, nil).Expect(t, http.StatusCreated)
	if m := read(t, pi, "settings_available"); string(m["version"]) != "2" {
		t.Fatalf("settings_available: %v", m)
	}

	// De Pi verbindt opnieuw, nu bij A: de oude verbinding bij B wordt gesloten.
	pi2 := dialDevice(t, a, dev.Token)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := pi.Read(ctx); websocket.CloseStatus(err) != 4000 {
		t.Fatalf("oude verbinding bij B: %v", err)
	}
	waitFor(t, "verbinding alleen bij A", func() bool {
		return len(b.Hub().LocalDevices()) == 0 && len(a.Hub().LocalDevices()) == 1 && b.Hub().Online(dev.ID)
	})

	// Ontkoppelen via B sluit de verbinding bij A.
	b.Do(t, "POST", "/v1/devices/"+dev.ID+"/revoke", b.Token(t, org, "admin"), nil).Expect(t, http.StatusOK)
	if _, _, err := pi2.Read(ctx); websocket.CloseStatus(err) != 4003 {
		t.Fatalf("na ontkoppelen via B: %v", err)
	}
}

func TestStaffWebSocketAuth(t *testing.T) {
	env := devicestest.New(t)
	org := devicestest.SeedOrg(t, env.DB, "linde")
	other := devicestest.SeedOrg(t, env.DB, "eik")
	dev := env.Pair(t, org, devicestest.NewDeviceKey(t))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, resp, err := websocket.Dial(ctx, wsURL(env, "/v1/live/ws"), &websocket.DialOptions{Subprotocols: []string{live.Subprotocol}})
	if err == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("zonder token: %v", err)
	}
	_, resp, err = websocket.Dial(ctx, wsURL(env, "/v1/live/ws"), &websocket.DialOptions{Subprotocols: []string{live.Subprotocol, "bearer.onzin"}})
	if err == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("met ongeldig token: %v", err)
	}
	// Een medewerker van een andere organisatie kan dit apparaat niet volgen.
	_, resp, err = websocket.Dial(ctx, wsURL(env, "/v1/live/ws?device_id="+dev.ID), &websocket.DialOptions{
		Subprotocols: []string{live.Subprotocol, "bearer." + env.Token(t, other, "admin")}})
	if err == nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("apparaat van een andere organisatie: %v", err)
	}
	// En krijgt geen updates van apparaten van een andere organisatie.
	staff := dialStaff(t, env, env.Token(t, other, "admin"), "")
	pi := dialDevice(t, env, dev.Token)
	sendReport(t, pi, dev, signing.ReportStatus, status("rust"))
	send(t, staff, map[string]any{"t": "ping"})
	rctx, rcancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer rcancel()
	for {
		_, data, err := staff.Read(rctx)
		if err != nil {
			break // time-out: niets ontvangen behalve pong
		}
		if strings.Contains(string(data), "device_status") {
			t.Fatalf("medewerker van een andere organisatie kreeg %s", data)
		}
	}
}

func TestParseStatus(t *testing.T) {
	ok := `{"t":"status","ts":"2026-11-30T10:31:02+01:00","toestand":"rust","settings_version":3,"extra":true}`
	s, err := live.ParseStatus([]byte(ok))
	if err != nil || s.Toestand != "rust" || s.Waarschuwingen == nil {
		t.Fatalf("geldige status: %v", err)
	}
	for _, bad := range []string{
		`{"ts":"gisteren","toestand":"rust","settings_version":1}`,
		`{"ts":"2026-11-30T10:31:02+01:00","toestand":"dansen","settings_version":1}`,
		`{"ts":"2026-11-30T10:31:02+01:00","toestand":"rust","volume":120,"settings_version":1}`,
		`{"ts":"2026-11-30T10:31:02+01:00","toestand":"rust","fout":"` + strings.Repeat("x", 201) + `","settings_version":1}`,
		`niet eens json`,
	} {
		if _, err := live.ParseStatus([]byte(bad)); err == nil {
			t.Errorf("status hoort geweigerd te worden: %s", bad)
		}
	}
}
