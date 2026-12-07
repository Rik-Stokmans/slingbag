package live_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/devices/devicestest"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/live"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/signing"
)

// Een volume-opdracht past ook het volume van de cliënt aan, zodat het volgende
// instellingenpakket het nieuwe volume houdt.
func TestVolumeCommandStoresClientVolume(t *testing.T) {
	env := devicestest.New(t)
	org := devicestest.SeedOrg(t, env.DB, "linde")
	dev := env.Pair(t, org, devicestest.NewDeviceKey(t))
	begeleider := env.Token(t, org, "begeleider")
	ctx := context.Background()
	volume := func() int {
		t.Helper()
		var v int
		if err := env.DB.Admin.QueryRow(ctx, `SELECT volume FROM clients WHERE id = $1`, org.Client).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := volume(); v != 70 {
		t.Fatalf("beginvolume %d", v)
	}
	cmd := func(args map[string]any) {
		t.Helper()
		env.Do(t, "POST", "/v1/devices/"+dev.ID+"/commands", begeleider, map[string]any{"command": "volume", "args": args}).
			Expect(t, http.StatusCreated)
	}
	// Zonder bekende status telt de stap op bij het volume van de cliënt.
	cmd(map[string]any{"stap": -10})
	if v := volume(); v != 60 {
		t.Fatalf("na stap -10: %d", v)
	}
	// Met een nieuwere gemelde status (volume 40 op het apparaat) telt de stap daarbij op.
	// (Rapporttijden zijn hele seconden; even wachten zodat de melding echt nieuwer is.)
	time.Sleep(1100 * time.Millisecond)
	st := status("rust")
	st["volume"] = 40
	env.Do(t, "POST", "/v1/relay/devices/"+dev.ID+"/status", begeleider, dev.Report(t, signing.ReportStatus, st)).Expect(t, http.StatusNoContent)
	cmd(map[string]any{"stap": 15})
	if v := volume(); v != 55 {
		t.Fatalf("na stap +15 vanaf 40: %d", v)
	}
	cmd(map[string]any{"volume": 100})
	cmd(map[string]any{"stap": 50}) // begrensd op 100
	if v := volume(); v != 100 {
		t.Fatalf("na volume 100 en stap 50: %d", v)
	}
	// Het volgende pakket (voorbeeld) heeft het nieuwe volume.
	var preview struct {
		Payload struct {
			Volume int `json:"volume"`
		} `json:"payload"`
	}
	env.Do(t, "GET", "/v1/clients/"+org.Client+"/settings-preview", begeleider, nil).Expect(t, http.StatusOK).JSON(t, &preview)
	if preview.Payload.Volume != 100 {
		t.Fatalf("volume in het pakket: %d", preview.Payload.Volume)
	}
	// Andere opdrachten laten het volume met rust; de wijziging staat in het auditlog.
	env.Do(t, "POST", "/v1/devices/"+dev.ID+"/commands", begeleider, map[string]any{"command": "stop"}).Expect(t, http.StatusCreated)
	var n int
	if err := env.DB.Admin.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'client.updated' AND entity_id = $1
		AND details->>'via' = 'live_opdracht'`, org.Client).Scan(&n); err != nil || n != 3 {
		t.Fatalf("auditregels voor het volume: %d %v", n, err)
	}
}

// Doorgeven voor een ontkoppeld apparaat werkt niet, ook niet met een geldige handtekening.
func TestRelayRevokedDevice(t *testing.T) {
	env := devicestest.New(t)
	org := devicestest.SeedOrg(t, env.DB, "linde")
	dev := env.Pair(t, org, devicestest.NewDeviceKey(t))
	begeleider := env.Token(t, org, "begeleider")

	var issued live.Issued
	env.Do(t, "POST", "/v1/devices/"+dev.ID+"/commands", begeleider, map[string]any{"command": "stop"}).
		Expect(t, http.StatusCreated).JSON(t, &issued)
	env.Do(t, "POST", "/v1/devices/"+dev.ID+"/revoke", begeleider, nil).Expect(t, http.StatusOK)

	ack := dev.Report(t, signing.ReportCommandAck, map[string]any{"cmd_id": issued.Token.CmdID, "result": "ok"})
	env.Do(t, "POST", "/v1/relay/devices/"+dev.ID+"/command-acks", begeleider, ack).Expect(t, http.StatusConflict)
	env.Do(t, "POST", "/v1/relay/devices/"+dev.ID+"/status", begeleider, dev.Report(t, signing.ReportStatus, status("rust"))).
		Expect(t, http.StatusConflict)

	var list struct{ Items []live.CommandRecord }
	env.Do(t, "GET", "/v1/devices/"+dev.ID+"/commands", begeleider, nil).Expect(t, http.StatusOK).JSON(t, &list)
	if list.Items[0].AckedAt != nil {
		t.Fatalf("bevestiging van een ontkoppeld apparaat is bewaard: %+v", list.Items[0])
	}
	var rec live.StatusRecord
	env.Do(t, "GET", "/v1/devices/"+dev.ID+"/status", begeleider, nil).Expect(t, http.StatusOK).JSON(t, &rec)
	if string(rec.Status) != "null" {
		t.Fatalf("status van een ontkoppeld apparaat is bewaard: %s", rec.Status)
	}
}

// Een ondertekende status met een tijd ver in de toekomst blokkeerde eerder elke latere status
// (die gold dan als "verouderd"). Nu weigert de API een tijd die meer dan 5 minuten voorloopt,
// via de telefoon en over de WebSocket, en komen latere echte statussen gewoon binnen.
func TestStatusFromTheFutureRefused(t *testing.T) {
	env := devicestest.New(t)
	org := devicestest.SeedOrg(t, env.DB, "linde")
	dev := env.Pair(t, org, devicestest.NewDeviceKey(t))
	begeleider := env.Token(t, org, "begeleider")
	statusPath := "/v1/relay/devices/" + dev.ID + "/status"

	future := dev.ReportAt(t, signing.ReportStatus, status("pauze"), time.Now().Add(24*time.Hour))
	env.Do(t, "POST", statusPath, begeleider, future).Expect(t, http.StatusUnprocessableEntity)
	// Net binnen de marge (klokverschil van een paar minuten) mag wel.
	soon := dev.ReportAt(t, signing.ReportStatus, status("pauze"), time.Now().Add(4*time.Minute))
	env.Do(t, "POST", statusPath, begeleider, soon).Expect(t, http.StatusNoContent)

	// Over de WebSocket: geweigerd met een foutmelding, en de bewaarde status blijft de vorige.
	pi := dialDevice(t, env, dev.Token)
	send(t, pi, map[string]any{"t": "report",
		"report": json.RawMessage(dev.ReportAt(t, signing.ReportStatus, status("begeleiding"), time.Now().Add(time.Hour)))})
	if m := read(t, pi, "fout"); !strings.Contains(m.str("message"), "toekomst") {
		t.Fatalf("melding: %v", m)
	}
	var rec live.StatusRecord
	env.Do(t, "GET", "/v1/devices/"+dev.ID+"/status", begeleider, nil).Expect(t, http.StatusOK).JSON(t, &rec)
	if !strings.Contains(string(rec.Status), `"pauze"`) {
		t.Fatalf("status uit de toekomst is bewaard: %s", rec.Status)
	}
	// Een latere echte status (na de vorige) komt gewoon binnen.
	later := dev.ReportAt(t, signing.ReportStatus, status("rust"), time.Now().Add(4*time.Minute+30*time.Second))
	env.Do(t, "POST", statusPath, begeleider, later).Expect(t, http.StatusNoContent)
}
