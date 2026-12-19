package devices_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/devices"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/devices/devicestest"
)

// Mislukte pogingen per koppelcode staan in de database; na 5 is de code verbrand, ook voor het
// juiste apparaat en over API-instanties heen.
func TestPairingFailuresBurnCode(t *testing.T) {
	env := devicestest.New(t)
	other := devicestest.NewOn(t, env.DB) // tweede API-instantie op dezelfde database
	org := devicestest.SeedOrg(t, env.DB, "linde")
	ctx := context.Background()

	var code devices.PairingCode
	env.Do(t, "POST", "/v1/clients/"+org.Client+"/pairing-codes", env.Token(t, org, "admin"), nil).
		Expect(t, http.StatusCreated).JSON(t, &code)
	key := devicestest.NewDeviceKey(t)

	badProof := func() any {
		c := claimBody(t, "AAAA-BBBB", key)
		c.Code = code.Code
		return c
	}
	// Om en om bij beide instanties: samen 5 mislukte pogingen.
	for i := 0; i < devices.MaxPairingFailures; i++ {
		e := env
		if i%2 == 1 {
			e = other
		}
		e.Do(t, "POST", "/v1/pairing/claim", "", badProof()).Expect(t, http.StatusBadRequest)
	}
	var failed int
	var burned bool
	if err := env.DB.Admin.QueryRow(ctx, `SELECT failed_attempts, burned_at IS NOT NULL FROM pairing_codes WHERE code_hash = $1`,
		devices.CodeHash(code.Code)).Scan(&failed, &burned); err != nil {
		t.Fatal(err)
	}
	if failed != 5 || !burned {
		t.Fatalf("na 5 pogingen: teller %d, verbrand %v", failed, burned)
	}
	// Nu werkt ook een juist verzoek niet meer.
	env.Do(t, "POST", "/v1/pairing/claim", "", claimBody(t, code.Code, key)).Expect(t, http.StatusNotFound)

	// Hergebruik van een gebruikte code door een ander apparaat telt ook als mislukte poging.
	var code2 devices.PairingCode
	env.Do(t, "POST", "/v1/clients/"+org.Client+"/pairing-codes", env.Token(t, org, "admin"), nil).
		Expect(t, http.StatusCreated).JSON(t, &code2)
	var first devices.ClaimResult
	env.Do(t, "POST", "/v1/pairing/claim", "", claimBody(t, code2.Code, key)).Expect(t, http.StatusCreated).JSON(t, &first)
	for i := 0; i < devices.MaxPairingFailures; i++ {
		other.Do(t, "POST", "/v1/pairing/claim", "", claimBody(t, code2.Code, devicestest.NewDeviceKey(t))).Expect(t, http.StatusConflict)
	}
	// Daarna is de code verbrand: ook het eigen herhaalde verzoek krijgt 404.
	env.Do(t, "POST", "/v1/pairing/claim", "", claimBody(t, code2.Code, key)).Expect(t, http.StatusNotFound)
	// Het apparaat zelf blijft gewoon gekoppeld.
	var revoked bool
	if err := env.DB.Admin.QueryRow(ctx, `SELECT revoked_at IS NOT NULL FROM devices WHERE id = $1`, first.DeviceID).Scan(&revoked); err != nil || revoked {
		t.Fatalf("apparaat na verbranden van de code: ingetrokken=%v %v", revoked, err)
	}
}

// POST /v1/device/unpair: het apparaat ontkoppelt zichzelf.
func TestDeviceUnpair(t *testing.T) {
	env := devicestest.New(t)
	org := devicestest.SeedOrg(t, env.DB, "linde")
	dev := env.Pair(t, org, devicestest.NewDeviceKey(t))
	ctx := context.Background()

	env.Do(t, "POST", "/v1/device/unpair", "", nil).Expect(t, http.StatusUnauthorized)
	env.Do(t, "POST", "/v1/device/unpair", env.Token(t, org, "admin"), nil).Expect(t, http.StatusUnauthorized)
	env.Do(t, "POST", "/v1/device/unpair", dev.Token, nil).Expect(t, http.StatusNoContent)

	var revoked bool
	var actor *string
	if err := env.DB.Admin.QueryRow(ctx, `SELECT d.revoked_at IS NOT NULL,
			(SELECT actor_device_id::text FROM audit_log WHERE action = 'device.unpaired' AND entity_id = d.id::text)
		FROM devices d WHERE d.id = $1`, dev.ID).Scan(&revoked, &actor); err != nil {
		t.Fatal(err)
	}
	if !revoked || actor == nil || *actor != dev.ID {
		t.Fatalf("na ontkoppelen: ingetrokken=%v, actor=%v", revoked, actor)
	}
	// Het token werkt meteen niet meer, ook niet voor nog eens ontkoppelen.
	env.Do(t, "GET", "/v1/device/settings", dev.Token, nil).Expect(t, http.StatusForbidden)
	env.Do(t, "POST", "/v1/device/unpair", dev.Token, nil).Expect(t, http.StatusForbidden)
	// Dezelfde slingbag kan daarna opnieuw koppelen (nieuw apparaat-id).
	again := env.Pair(t, org, dev.Key)
	if again.ID == dev.ID {
		t.Fatal("opnieuw koppelen moet een nieuw apparaat-id geven")
	}
}
