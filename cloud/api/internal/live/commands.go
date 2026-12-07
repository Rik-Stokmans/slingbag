package live

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/signing"
)

var keyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)

// CommandRequest is de body van POST /v1/devices/{id}/commands.
type CommandRequest struct {
	Command string          `json:"command"`
	Args    json.RawMessage `json:"args"`
}

type volumeArgs struct {
	Volume *int `json:"volume,omitempty"`
	Stap   *int `json:"stap,omitempty"`
}

type helpArgs struct {
	Soort string `json:"soort"`
}

type profileArgs struct {
	Profiel string `json:"profiel"`
}

type inviteArgs struct {
	Activiteit string `json:"activiteit"`
}

func strictDecode(raw json.RawMessage, dst any) error {
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		raw = json.RawMessage("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("meer dan één waarde")
	}
	return nil
}

// ValidateCommand controleert een opdracht volgens het contract en geeft de genormaliseerde
// argumenten terug (canonieke JSON). fields bevat per veld een Nederlandse melding.
func ValidateCommand(req CommandRequest) (json.RawMessage, map[string]string) {
	fields := map[string]string{}
	var args any
	switch req.Command {
	case "volume":
		var a volumeArgs
		switch {
		case strictDecode(req.Args, &a) != nil:
			fields["args"] = "Geef volume (0-100) of stap (-100 tot 100)."
		case (a.Volume == nil) == (a.Stap == nil):
			fields["args"] = "Geef precies één van volume of stap."
		case a.Volume != nil && (*a.Volume < 0 || *a.Volume > 100):
			fields["args.volume"] = "Het volume moet tussen 0 en 100 liggen."
		case a.Stap != nil && (*a.Stap < -100 || *a.Stap > 100):
			fields["args.stap"] = "De stap moet tussen -100 en 100 liggen."
		}
		args = a
	case "hulp_begeleider":
		var a helpArgs
		if err := strictDecode(req.Args, &a); err != nil || !slices.Contains([]string{"aanwijzing", "voorgedaan", "overgenomen"}, a.Soort) {
			fields["args.soort"] = "Kies aanwijzing, voorgedaan of overgenomen."
		}
		args = a
	case "profiel":
		var a profileArgs
		if err := strictDecode(req.Args, &a); err != nil || !keyPattern.MatchString(a.Profiel) {
			fields["args.profiel"] = "Kies een bestaand profiel."
		}
		args = a
	case "uitnodigen":
		var a inviteArgs
		if err := strictDecode(req.Args, &a); err != nil || !keyPattern.MatchString(a.Activiteit) {
			fields["args.activiteit"] = "Kies een bestaande activiteit."
		}
		args = a
	case "stop":
		var a struct{}
		if err := strictDecode(req.Args, &a); err != nil {
			fields["args"] = "De opdracht stop heeft geen argumenten."
		}
		args = a
	default:
		fields["command"] = "Kies volume, hulp_begeleider, profiel, uitnodigen of stop."
	}
	if len(fields) > 0 {
		return nil, fields
	}
	canonical, err := signing.Marshal(args)
	if err != nil {
		return nil, map[string]string{"args": "De argumenten zijn ongeldig."}
	}
	return canonical, nil
}

// newUUID maakt een willekeurige UUID (versie 4).
func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// commandRow is een opdracht zoals in device_commands; genoeg om het token opnieuw te maken.
type commandRow struct {
	ID        string
	DeviceID  string
	Command   string
	Args      []byte
	IssuedAt  time.Time
	ExpiresAt time.Time
}

// token maakt het ondertekende opdrachttoken. Ed25519 is deterministisch: elke instantie met
// dezelfde cloudsleutel maakt uit dezelfde rij precies hetzelfde token.
func (r commandRow) token(s signing.Signer) (signing.CommandToken, error) {
	args, err := signing.Canonicalize(r.Args)
	if err != nil {
		return signing.CommandToken{}, err
	}
	return s.SignCommand(signing.CommandToken{
		CmdID: r.ID, DeviceID: r.DeviceID, Command: r.Command, Args: args,
		IssuedAt: signing.FormatTime(r.IssuedAt), ExpiresAt: signing.FormatTime(r.ExpiresAt),
	})
}

func loadCommand(ctx context.Context, tx pgx.Tx, deviceID, cmdID string) (commandRow, error) {
	var r commandRow
	err := tx.QueryRow(ctx, `SELECT id::text, device_id::text, command, args, issued_at, expires_at
		FROM device_commands WHERE id = $1 AND device_id = $2`, cmdID, deviceID).
		Scan(&r.ID, &r.DeviceID, &r.Command, &r.Args, &r.IssuedAt, &r.ExpiresAt)
	return r, err
}

// sendToken zet een opdracht in de wachtrij van een verbonden apparaat en legt de bezorging vast.
func (h *Hub) sendToken(ctx context.Context, c *deviceConn, tok signing.CommandToken) bool {
	if !c.enqueue(mustJSON(map[string]any{"t": "command", "command": tok})) {
		return false
	}
	if h.db != nil {
		err := h.systemTx(ctx, c.orgID, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE device_commands SET delivered_via = 'websocket'
				WHERE id = $1 AND device_id = $2 AND delivered_via IS NULL`, tok.CmdID, c.deviceID)
			return err
		})
		if err != nil {
			h.log.Warn("bezorging vastleggen mislukt", "cmd_id", tok.CmdID, "fout", err)
		}
	}
	return true
}

// deliverStored leest een opdracht uit de database en levert hem af aan een verbonden apparaat.
func (h *Hub) deliverStored(ctx context.Context, c *deviceConn, cmdID string) bool {
	var row commandRow
	err := h.systemTx(ctx, c.orgID, func(tx pgx.Tx) error {
		var err error
		row, err = loadCommand(ctx, tx, c.deviceID, cmdID)
		return err
	})
	if err != nil {
		h.log.Warn("opdracht lezen mislukt", "cmd_id", cmdID, "fout", err)
		return false
	}
	if h.now().After(row.ExpiresAt) {
		return false
	}
	tok, err := row.token(h.signer())
	if err != nil {
		h.log.Warn("opdracht ondertekenen mislukt", "cmd_id", cmdID, "fout", err)
		return false
	}
	return h.sendToken(ctx, c, tok)
}

// deliverPending levert na het verbinden de opdrachten af die nog geldig zijn maar nooit
// zijn bezorgd (bijvoorbeeld omdat het apparaat even weg was).
func (h *Hub) deliverPending(ctx context.Context, c *deviceConn) {
	if h.db == nil {
		return
	}
	var rows []commandRow
	err := h.systemTx(ctx, c.orgID, func(tx pgx.Tx) error {
		r, err := tx.Query(ctx, `SELECT id::text, device_id::text, command, args, issued_at, expires_at
			FROM device_commands WHERE device_id = $1 AND delivered_via IS NULL AND acked_at IS NULL
			AND expires_at > $2 ORDER BY issued_at`, c.deviceID, h.now())
		if err != nil {
			return err
		}
		rows, err = pgx.CollectRows(r, func(row pgx.CollectableRow) (commandRow, error) {
			var x commandRow
			err := row.Scan(&x.ID, &x.DeviceID, &x.Command, &x.Args, &x.IssuedAt, &x.ExpiresAt)
			return x, err
		})
		return err
	})
	if err != nil {
		h.log.Warn("openstaande opdrachten lezen mislukt", "device_id", c.deviceID, "fout", err)
		return
	}
	for _, row := range rows {
		tok, err := row.token(h.signer())
		if err == nil && h.sendToken(ctx, c, tok) {
			_ = h.publish(ctx, nil, busMsg{K: kindDelivered, OrgID: c.orgID, DeviceID: c.deviceID, CmdID: row.ID})
		}
	}
}

// Delivery-waarden in CommandIssued.
const (
	DeliveryWebSocket = "websocket"
	DeliveryRelay     = "relay_nodig"
)

// Issued is CommandIssued uit het contract.
type Issued struct {
	Token    signing.CommandToken `json:"token"`
	Delivery string               `json:"delivery"`
}

// ErrDeviceNotFound: het apparaat bestaat niet in deze organisatie.
var ErrDeviceNotFound = errors.New("live: apparaat niet gevonden")

// ErrDeviceRevoked: het apparaat is ontkoppeld.
var ErrDeviceRevoked = errors.New("live: apparaat ontkoppeld")

// Issue legt een gecontroleerde opdracht vast, ondertekent hem en bezorgt hem via de WebSocket
// als het apparaat (bij deze of een andere instantie) verbonden is. tx moet in de organisatie
// van de medewerker lopen; publish gebeurt binnen tx, dus pas na commit zichtbaar.
func (h *Hub) issue(ctx context.Context, beginTx func(func(pgx.Tx) error) error, orgID, deviceID, userID, command string,
	args json.RawMessage, ttl time.Duration) (Issued, error) {
	now := h.now().UTC().Truncate(time.Second)
	row := commandRow{ID: newUUID(), DeviceID: deviceID, Command: command, Args: args, IssuedAt: now,
		ExpiresAt: now.Add(ttl).Truncate(time.Second)}
	tok, err := row.token(h.signer())
	if err != nil {
		return Issued{}, err
	}
	local := h.localDevice(deviceID)
	if local != nil && local.orgID != orgID {
		local = nil
	}
	remoteOnline := local == nil && h.Online(deviceID)
	var wait chan struct{}
	if remoteOnline {
		wait = h.waitFor(row.ID)
		defer h.stopWaiting(row.ID)
	}
	err = beginTx(func(tx pgx.Tx) error {
		var revoked bool
		err := tx.QueryRow(ctx, `SELECT revoked_at IS NOT NULL FROM devices WHERE id = $1`, deviceID).Scan(&revoked)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDeviceNotFound
		}
		if err != nil {
			return err
		}
		if revoked {
			return ErrDeviceRevoked
		}
		var issuedBy *string
		if userID != "" {
			issuedBy = &userID
		}
		if _, err := tx.Exec(ctx, `INSERT INTO device_commands (id, org_id, device_id, command, args, issued_by, issued_at, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, row.ID, orgID, deviceID, command, []byte(args), issuedBy, row.IssuedAt, row.ExpiresAt); err != nil {
			return err
		}
		if local == nil {
			// Een andere instantie heeft misschien de WebSocket; die leest de rij na de commit.
			return h.publish(ctx, tx, busMsg{K: kindCommand, OrgID: orgID, DeviceID: deviceID, CmdID: row.ID})
		}
		return nil
	})
	if err != nil {
		return Issued{}, err
	}
	out := Issued{Token: tok, Delivery: DeliveryRelay}
	switch {
	case local != nil:
		if h.sendToken(ctx, local, tok) {
			out.Delivery = DeliveryWebSocket
		}
	case wait != nil:
		timer := time.NewTimer(h.opts.DeliveryWait)
		defer timer.Stop()
		select {
		case <-wait:
			out.Delivery = DeliveryWebSocket
		case <-timer.C:
		case <-ctx.Done():
		}
	}
	return out, nil
}

// CommandAck is de bevestiging van het apparaat (WebSocket of relay).
type CommandAck struct {
	CmdID   string `json:"cmd_id"`
	Result  string `json:"result"`
	Message string `json:"message,omitempty"`
}

// Validate controleert een bevestiging.
func (a CommandAck) Validate() map[string]string {
	fields := map[string]string{}
	if !uuidPattern.MatchString(a.CmdID) {
		fields["cmd_id"] = "Ongeldig opdracht-id."
	}
	if !slices.Contains([]string{"ok", "fout", "verlopen", "geweigerd"}, a.Result) {
		fields["result"] = "Kies ok, fout, verlopen of geweigerd."
	}
	if len([]rune(a.Message)) > 300 {
		fields["message"] = "De melding is te lang (hooguit 300 tekens)."
	}
	return fields
}

// storeAck legt een bevestiging vast. Alleen de eerste bevestiging telt; false als de
// opdracht niet bestaat of al bevestigd was.
func storeAck(ctx context.Context, tx pgx.Tx, deviceID string, a CommandAck, via string) (bool, error) {
	var msg *string
	if a.Message != "" {
		msg = &a.Message
	}
	tag, err := tx.Exec(ctx, `UPDATE device_commands SET acked_at = now(), result = $3, message = $4,
		delivered_via = coalesce(delivered_via, $5) WHERE id = $1 AND device_id = $2 AND acked_at IS NULL`,
		a.CmdID, deviceID, a.Result, msg, via)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// CommandRecord is één opdracht in GET /v1/devices/{id}/commands.
type CommandRecord struct {
	CmdID        string          `json:"cmd_id"`
	Command      string          `json:"command"`
	Args         json.RawMessage `json:"args"`
	IssuedBy     *string         `json:"issued_by"`
	IssuedAt     time.Time       `json:"issued_at"`
	ExpiresAt    time.Time       `json:"expires_at"`
	DeliveredVia *string         `json:"delivered_via"`
	AckedAt      *time.Time      `json:"acked_at"`
	Result       *string         `json:"result"`
	Message      *string         `json:"message"`
}

const commandColumns = `id::text, command, args, issued_by::text, issued_at, expires_at, delivered_via, acked_at, result, message`

func scanCommand(row pgx.Row) (CommandRecord, error) {
	var c CommandRecord
	var args []byte
	err := row.Scan(&c.CmdID, &c.Command, &args, &c.IssuedBy, &c.IssuedAt, &c.ExpiresAt, &c.DeliveredVia, &c.AckedAt, &c.Result, &c.Message)
	c.Args = args
	return c, err
}

// pushCommandResult stuurt het resultaat van een opdracht naar de medewerkers op deze instantie.
func (h *Hub) pushCommandResult(ctx context.Context, orgID, deviceID, cmdID string) {
	subs := h.staffFor(orgID, deviceID)
	if len(subs) == 0 || h.db == nil {
		return
	}
	var rec CommandRecord
	err := h.systemTx(ctx, orgID, func(tx pgx.Tx) error {
		var err error
		rec, err = scanCommand(tx.QueryRow(ctx, `SELECT `+commandColumns+` FROM device_commands WHERE id = $1 AND device_id = $2`, cmdID, deviceID))
		return err
	})
	if err != nil {
		h.log.Warn("opdrachtresultaat lezen mislukt", "cmd_id", cmdID, "fout", err)
		return
	}
	msg := mustJSON(map[string]any{"t": "command_result", "device_id": deviceID, "cmd_id": cmdID,
		"result": rec.Result, "message": rec.Message})
	for _, s := range subs {
		s.enqueue(msg)
	}
}
