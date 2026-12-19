package signing

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// Vaste seeds voor de testvectoren. NOOIT in productie gebruiken.
var (
	TestCloudSeed  = mustHex("000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
	TestDeviceSeed = mustHex("1f1e1d1c1b1a191817161514131211100f0e0d0c0b0a09080706050403020100")
)

const (
	TestCloudKeyID = "cloud-test-1"
	TestDeviceID   = "5b0f3a52-8c1e-4d7a-9f2b-6e4c1d2a3b4c"
	TestOrgID      = "0e6f2c4a-1b3d-4e5f-8a9b-0c1d2e3f4a5b"
	TestClientID   = "7c3e9a10-2f4b-4c6d-8e0f-1a2b3c4d5e6f"
)

// TestDeviceReports zijn de rapporten (nog zonder handtekening) zoals de Pi ze met
// slingbag/cloud/protocol.py:device_report maakt: een opdrachtbevestiging, een geweigerd
// instellingenpakket en een status. De body is het bericht zoals de Pi het via bluetooth of de
// WebSocket zou sturen, inclusief het veld "t".
var TestDeviceReports = []DeviceReport{
	{DeviceID: TestDeviceID, Kind: ReportCommandAck, TS: "2026-11-30T09:20:05Z",
		Body: json.RawMessage(`{"t":"ack","cmd_id":"c0ffee00-1111-4222-8333-444455556666","result":"ok","message":"Volume 50."}`)},
	{DeviceID: TestDeviceID, Kind: ReportSettingsResult, TS: "2026-11-30T09:16:00Z",
		Body: json.RawMessage(`{"t":"settings_result","version":42,"result":"geweigerd","errors":["Volume moet tussen 0 en 100 liggen."]}`)},
	{DeviceID: TestDeviceID, Kind: ReportStatus, TS: "2026-11-30T09:31:02Z",
		Body: json.RawMessage(`{"t":"status","ts":"2026-11-30T10:31:02+01:00","toestand":"begeleiding","activiteit":"koffie","stap":2,"stappen":4,"sessie":"s-8f2a","profiel":"standaard","volume":60,"lamp":"aan","fout":null,"hulp_fase":null,"speaker_verbonden":true,"software":"0.6.0","settings_version":42,"waarschuwingen":[]}`)},
}

func mustHex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

// TestVectors is de inhoud van docs/protocol-testvectors.json.
type TestVectors struct {
	Description     string            `json:"description"`
	Generator       string            `json:"generator"`
	ProtocolVersion int               `json:"protocol_version"`
	SigningInput    string            `json:"signing_input_rule"`
	Domains         map[string]string `json:"domains"`
	Keys            map[string]KeyVec `json:"keys"`
	CanonicalJSON   []CanonicalVec    `json:"canonical_json"`
	Settings        SignedVec         `json:"settings_package"`
	Command         SignedVec         `json:"command_token"`
	Challenge       ChallengeVec      `json:"device_challenge"`
	DeviceToken     TokenVec          `json:"device_token"`
	PairingClaim    SignedVec         `json:"pairing_claim"`
	EventBatch      SignedVec         `json:"event_batch"`
	RelayToken      SignedVec         `json:"relay_token"`
	DeviceReport    SignedVec         `json:"device_report"`
	EventAck        SignedVec         `json:"event_ack"`
	// DeviceReports zijn de drie soorten rapport precies zoals de Pi ze maakt (body met "t", zoals
	// over bluetooth en de WebSocket); zo testen Go en Python tegen dezelfde bytes.
	DeviceReports []SignedVec `json:"device_reports"`
}

// KeyVec beschrijft een testsleutel.
type KeyVec struct {
	KeyID       string `json:"key_id,omitempty"`
	SeedHex     string `json:"seed_hex"`
	PublicKey   string `json:"public_key"`
	Fingerprint string `json:"fingerprint"`
}

// CanonicalVec is één canonicalisatiegeval; bij Error moet de invoer worden geweigerd.
type CanonicalVec struct {
	Name      string `json:"name"`
	Input     string `json:"input"`
	Canonical string `json:"canonical,omitempty"`
	Error     bool   `json:"error,omitempty"`
}

// SignedVec is een ondertekend bericht met alle tussenstappen.
type SignedVec struct {
	Domain            string          `json:"domain"`
	SignedBy          string          `json:"signed_by"`
	Message           json.RawMessage `json:"message"`
	UnsignedCanonical string          `json:"unsigned_canonical"`
	SigningInputHex   string          `json:"signing_input_hex"`
	Signature         string          `json:"signature"`
}

// ChallengeVec bevat de uitdaging van de cloud en het antwoord van het apparaat.
type ChallengeVec struct {
	Challenge         SignedVec       `json:"challenge"`
	Response          json.RawMessage `json:"response"`
	ResponseCanonical string          `json:"device_signed_canonical"`
	ResponseInputHex  string          `json:"device_signing_input_hex"`
	DeviceSignature   string          `json:"device_signature"`
	VerifyAt          string          `json:"verify_at"`
}

// TokenVec is een apparaattoken met zijn claims.
type TokenVec struct {
	Claims          json.RawMessage `json:"claims"`
	ClaimsCanonical string          `json:"claims_canonical"`
	Token           string          `json:"token"`
	VerifyAt        string          `json:"verify_at"`
}

// TestSettingsPayload is een realistisch deel van config.json van de Pi.
const TestSettingsPayload = `{
  "taal": "nl",
  "volume": 70,
  "lampje": "discreet",
  "profiel": "standaard",
  "profielen": [
    {"id": "standaard", "naam": "Standaard", "spreeksnelheid": 1.0, "antwoord_wachttijd_s": 60, "knopuitleg": true, "korte_stappen": false},
    {"id": "rustig", "naam": "Rustig", "spreeksnelheid": 0.85, "antwoord_wachttijd_s": 120, "knopuitleg": true, "korte_stappen": true}
  ],
  "tijden": {"uitstel_min": 15, "pauze_max_min": 30, "sessie_max_min": 90},
  "activiteiten": [
    {
      "id": "koffie",
      "naam": "koffiezetten",
      "uitnodiging": {"tekst": "Het is koffietijd ☕. Wil je koffiezetten?", "opname": null},
      "stappen": [
        {"tekst": "Pak je favoriete kopje.", "opname": null, "kort": "Kopje pakken."},
        {"tekst": "Zet het kopje onder het koffiezetapparaat.", "opname": null},
        {"tekst": "Druk op de knop van het apparaat.", "opname": null, "kort": "Knop indrukken."}
      ],
      "afsluiting": {"tekst": "Goed gedaan. Geniet van je koffie!", "opname": null},
      "en": {"naam": "making coffee", "stappen": []}
    }
  ],
  "planning": [
    {"id": "p-koffie-1", "activiteit": "koffie", "tijd": "10:30", "dagen": [1, 2, 3, 4, 5], "actief": true}
  ],
  "hulpknop": {
    "actief": true,
    "geheugen_bijwerken": true,
    "gesprekken_bewaren": false,
    "transcripten_delen": false,
    "bewaartermijn_dagen": 7,
    "spreekpauze_s": 1.6,
    "stilte_s": 10,
    "gesprek_max_min": 20,
    "gebruiker": {"naam": "Cliënt A", "aanspreekvorm": "u", "over": "Houdt van \"oude\" liedjes\nen de tuin.", "noodplan": "Bel 112 bij direct gevaar."},
    "begeleider": {"naam": "Team De Linde", "relatie": "zorgteam", "bereikbaar": true,
      "tijden": [{"van": "08:00", "tot": "17:00", "dagen": [1, 2, 3, 4, 5]}]}
  }
}`

func keyVec(seed []byte, keyID string) KeyVec {
	pub := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	return KeyVec{KeyID: keyID, SeedHex: hex.EncodeToString(seed), PublicKey: EncodePublicKey(pub), Fingerprint: KeyFingerprint(pub)}
}

func signedVec(domain, by string, msg any) (SignedVec, error) {
	raw, err := json.Marshal(msg)
	if err != nil {
		return SignedVec{}, err
	}
	var withSig struct {
		Signature string `json:"signature"`
	}
	_ = json.Unmarshal(raw, &withSig)
	unsigned, err := UnsignedCanonical(raw)
	if err != nil {
		return SignedVec{}, err
	}
	canon, err := Canonicalize(raw)
	if err != nil {
		return SignedVec{}, err
	}
	return SignedVec{
		Domain: domain, SignedBy: by, Message: canon,
		UnsignedCanonical: string(unsigned),
		SigningInputHex:   hex.EncodeToString(SigningInput(domain, unsigned)),
		Signature:         withSig.Signature,
	}, nil
}

// CanonicalCases zijn de canonicalisatiegevallen in de testvectoren.
var CanonicalCases = []CanonicalVec{
	{Name: "sleutels sorteren, ook genest en niet-ASCII", Input: `{"b":1,"a":{"d":true,"c":null},"é":"x","Z":0}`,
		Canonical: `{"Z":0,"a":{"c":null,"d":true},"b":1,"é":"x"}`},
	{Name: "witruimte weg", Input: " {\n  \"lijst\" : [ 1 , 2 ,\t3 ] ,\r\n \"leeg\" : { } , \"niets\": [ ] }\n",
		Canonical: `{"leeg":{},"lijst":[1,2,3],"niets":[]}`},
	{Name: "escapes in strings", Input: `{"s":"regel\neen\ttab \"aanhaling\" \\ \/ \u0001\u001f\u007f é ☕ 😀   <&>"}`,
		Canonical: "{\"s\":\"regel\\neen\\ttab \\\"aanhaling\\\" \\\\ / \\u0001\\u001f\u007f é ☕ 😀   <&>\"}"},
	{Name: "korte escapes voor stuurtekens", Input: `["\b\f\n\r\t\u000b"]`, Canonical: `["\b\f\n\r\t\u000b"]`},
	{Name: "getallen", Input: `[0,-0,1.0,1e2,0.9,-1.5,1.60,0.0001,123456789012345.6,9007199254740991,-9007199254740991,2.50,1E3,0.1e1]`,
		Canonical: `[0,0,1,100,0.9,-1.5,1.6,0.0001,123456789012345.6,9007199254740991,-9007199254740991,2.5,1000,1]`},
	{Name: "groot geheel getal met exponent", Input: `[1.5e15]`, Canonical: `[1500000000000000]`},
	{Name: "fout: dubbele sleutel", Input: `{"a":1,"a":2}`, Error: true},
	{Name: "fout: geheel getal te groot", Input: `[9007199254740992]`, Error: true},
	{Name: "fout: breuk te klein", Input: `[0.00001]`, Error: true},
	{Name: "fout: breuk te groot", Input: `[1000000000000000.5]`, Error: true},
	{Name: "fout: losse surrogaat", Input: `["\ud800"]`, Error: true},
	{Name: "fout: stuurteken zonder escape", Input: "[\"a\u0001b\"]", Error: true},
	{Name: "fout: extra tekens", Input: `{} {}`, Error: true},
	{Name: "fout: voorloopnul", Input: `[01]`, Error: true},
}

// BuildTestVectors maakt alle testvectoren deterministisch uit de vaste seeds.
func BuildTestVectors() (TestVectors, error) {
	cloud := Signer{KeyID: TestCloudKeyID, Key: ed25519.NewKeyFromSeed(TestCloudSeed)}
	device := ed25519.NewKeyFromSeed(TestDeviceSeed)
	v := TestVectors{
		Description: "Ed25519-testvectoren voor het slingbag-syncprotocol (docs/protocol.md). " +
			"Sleutels komen uit vaste seeds en zijn alleen voor tests.",
		Generator:       "cloud/api/cmd/testvectors",
		ProtocolVersion: 1,
		SigningInput:    "UTF-8(domain) || 0x0A || canonical_json(message zonder veld \"signature\")",
		Domains: map[string]string{
			"settings": DomainSettings, "command": DomainCommand, "challenge": DomainChallenge,
			"device_auth": DomainDeviceAuth, "device_token": DomainDeviceToken,
			"pairing_claim": DomainPairingClaim, "event_batch": DomainEventBatch, "relay": DomainRelay,
			"device_report": DomainDeviceReport, "event_ack": DomainEventAck,
		},
		Keys: map[string]KeyVec{
			"cloud":  keyVec(TestCloudSeed, TestCloudKeyID),
			"device": keyVec(TestDeviceSeed, ""),
		},
	}
	for _, c := range CanonicalCases {
		got, err := Canonicalize([]byte(c.Input))
		if c.Error != (err != nil) {
			return v, fmt.Errorf("canoniek geval %q: fout=%v", c.Name, err)
		}
		if !c.Error && string(got) != c.Canonical {
			return v, fmt.Errorf("canoniek geval %q: kreeg %s", c.Name, got)
		}
		v.CanonicalJSON = append(v.CanonicalJSON, c)
	}

	payload, err := Canonicalize([]byte(TestSettingsPayload))
	if err != nil {
		return v, err
	}
	pkg, err := cloud.SignSettings(SettingsPackage{
		DeviceID: TestDeviceID, Version: 42, IssuedAt: "2026-11-30T09:15:00Z", Payload: payload,
	})
	if err != nil {
		return v, err
	}
	if v.Settings, err = signedVec(DomainSettings, "cloud", pkg); err != nil {
		return v, err
	}

	cmd, err := cloud.SignCommand(CommandToken{
		CmdID: "c0ffee00-1111-4222-8333-444455556666", DeviceID: TestDeviceID, Command: "volume",
		Args: json.RawMessage(`{"stap":-10}`), IssuedAt: "2026-11-30T09:20:00Z", ExpiresAt: "2026-11-30T09:21:00Z",
	})
	if err != nil {
		return v, err
	}
	if v.Command, err = signedVec(DomainCommand, "cloud", cmd); err != nil {
		return v, err
	}

	ch, err := cloud.SignChallenge(Challenge{
		DeviceID: TestDeviceID, Nonce: B64.EncodeToString(mustHex("a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90")),
		ExpiresAt: "2026-11-30T09:01:00Z",
	})
	if err != nil {
		return v, err
	}
	if v.Challenge.Challenge, err = signedVec(DomainChallenge, "cloud", ch); err != nil {
		return v, err
	}
	resp, err := SignChallengeResponse(device, ch)
	if err != nil {
		return v, err
	}
	respRaw, err := Marshal(resp)
	if err != nil {
		return v, err
	}
	chCanon, err := Marshal(ch)
	if err != nil {
		return v, err
	}
	v.Challenge.Response = respRaw
	v.Challenge.ResponseCanonical = string(chCanon)
	v.Challenge.ResponseInputHex = hex.EncodeToString(SigningInput(DomainDeviceAuth, chCanon))
	v.Challenge.DeviceSignature = resp.DeviceSignature
	v.Challenge.VerifyAt = "2026-11-30T09:00:30Z"

	claims := DeviceClaims{DeviceID: TestDeviceID, OrgID: TestOrgID, ClientID: TestClientID,
		IssuedAt: "2026-11-30T09:00:30Z", Expires: "2026-11-30T09:15:30Z"}
	token, err := cloud.IssueDeviceToken(claims)
	if err != nil {
		return v, err
	}
	claims.KeyID = cloud.KeyID
	claimsCanon, err := Marshal(claims)
	if err != nil {
		return v, err
	}
	v.DeviceToken = TokenVec{Claims: claimsCanon, ClaimsCanonical: string(claimsCanon), Token: token,
		VerifyAt: "2026-11-30T09:05:00Z"}

	claim, err := SignPairingClaim(device, PairingClaim{
		Code: "K7QM-4R9X", DeviceInfo: json.RawMessage(`{"model":"Raspberry Pi 3B","software":"0.6.0"}`),
	})
	if err != nil {
		return v, err
	}
	claimBody, err := Marshal(claimProofBody{Code: NormalizePairingCode(claim.Code), PublicKey: claim.PublicKey})
	if err != nil {
		return v, err
	}
	claimRaw, err := Marshal(claim)
	if err != nil {
		return v, err
	}
	v.PairingClaim = SignedVec{Domain: DomainPairingClaim, SignedBy: "device", Message: claimRaw,
		UnsignedCanonical: string(claimBody), SigningInputHex: hex.EncodeToString(SigningInput(DomainPairingClaim, claimBody)),
		Signature: claim.Proof}

	batch := json.RawMessage(`{"device_id":"` + TestDeviceID + `","events":[` +
		`{"seq":101,"ts":"2026-11-30T10:30:00+01:00","type":"uitnodiging","session":"s-8f2a","state":"uitnodiging","activity":"koffie","step":null,"detail":"bron: planning; profiel standaard"},` +
		`{"seq":102,"ts":"2026-11-30T10:30:20+01:00","type":"keuze","session":"s-8f2a","state":"keuze","activity":"koffie","step":null,"detail":"beginnen"},` +
		`{"seq":103,"ts":"2026-11-30T14:02:11+01:00","type":"gesprek_samenvatting","session":"","state":"rust","activity":"","step":null,"detail":"",` +
		`"summary":{"category":"orientatie","outcome":"opgelost","urgent":false,"turns":4,"misunderstandings":1,"duration_s":95,"started_at":"2026-11-30T14:00:36+01:00","text":"Vroeg welke dag het is en of er vandaag bezoek komt."}},` +
		`{"seq":104,"ts":"2026-11-30T14:05:02+01:00","type":"hulpvraag","session":"","state":"hulpgesprek","activity":"","step":null,"detail":"",` +
		`"help_request":{"category":"praktisch","reason":"Zoekt waar de borden staan.","urgent":false,"outcome":"begeleider_gemeld","requested_at":"2026-11-30T14:05:02+01:00"}}` +
		`]}`)
	batchSig, err := SignEventBatch(device, batch)
	if err != nil {
		return v, err
	}
	var batchObj map[string]json.RawMessage
	_ = json.Unmarshal(batch, &batchObj)
	batchObj["signature"], _ = json.Marshal(batchSig)
	if v.EventBatch, err = signedVec(DomainEventBatch, "device", batchObj); err != nil {
		return v, err
	}
	relay, err := cloud.SignRelayToken(RelayToken{DeviceID: TestDeviceID, Scope: []string{"log"},
		IssuedAt: "2026-11-30T09:30:00Z", ExpiresAt: "2026-11-30T09:35:00Z"})
	if err != nil {
		return v, err
	}
	if v.RelayToken, err = signedVec(DomainRelay, "cloud", relay); err != nil {
		return v, err
	}
	report, err := SignDeviceReport(device, DeviceReport{DeviceID: TestDeviceID, Kind: ReportSettingsResult,
		Body: json.RawMessage(`{"errors":[],"result":"toegepast","version":42}`), TS: "2026-11-30T09:16:05Z"})
	if err != nil {
		return v, err
	}
	if v.DeviceReport, err = signedVec(DomainDeviceReport, "device", report); err != nil {
		return v, err
	}
	ack, err := cloud.SignEventAck(EventAck{DeviceID: TestDeviceID, AckSeq: 103, TS: "2026-11-30T13:02:15Z"})
	if err != nil {
		return v, err
	}
	if v.EventAck, err = signedVec(DomainEventAck, "cloud", ack); err != nil {
		return v, err
	}
	for _, r := range TestDeviceReports {
		signed, err := SignDeviceReport(device, r)
		if err != nil {
			return v, err
		}
		sv, err := signedVec(DomainDeviceReport, "device", signed)
		if err != nil {
			return v, err
		}
		v.DeviceReports = append(v.DeviceReports, sv)
	}
	return v, nil
}
