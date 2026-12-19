// Package signing maakt canonieke JSON en ondertekent of controleert die met Ed25519.
//
// De regels staan precies beschreven in docs/protocol.md (paragraaf "Canonieke JSON").
// Go (cloud) en Python (Pi) moeten voor dezelfde invoer exact dezelfde bytes maken;
// docs/protocol-testvectors.json bevat de vectoren waartegen beide kanten testen.
package signing

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"unicode/utf16"
	"unicode/utf8"
)

// MaxSafeInteger is het grootste gehele getal dat in canonieke JSON mag staan (2^53-1).
const MaxSafeInteger = 1<<53 - 1

const maxDepth = 64

// ErrNotCanonicalizable betekent dat de invoer geen geldige of toegestane JSON is.
var ErrNotCanonicalizable = errors.New("signing: JSON niet canoniek te maken")

type kind int

const (
	kNull kind = iota
	kBool
	kNumber
	kString
	kArray
	kObject
)

// value is een geparste JSON-waarde. Getallen bewaren we al in canonieke vorm.
type value struct {
	kind   kind
	b      bool
	str    string // string of canoniek getal
	arr    []value
	obj    map[string]value
	keyOrd []string
}

// Canonicalize zet JSON-tekst om naar canonieke bytes.
func Canonicalize(data []byte) ([]byte, error) {
	v, err := parse(data)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	writeValue(&buf, v)
	return buf.Bytes(), nil
}

// Marshal codeert v met encoding/json en maakt het resultaat canoniek.
func Marshal(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return Canonicalize(raw)
}

// IsCanonical meldt of data al exact in canonieke vorm staat.
func IsCanonical(data []byte) bool {
	c, err := Canonicalize(data)
	return err == nil && bytes.Equal(c, data)
}

// --- parser ---------------------------------------------------------------

type parser struct {
	data []byte
	pos  int
}

func fail(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrNotCanonicalizable, fmt.Sprintf(format, args...))
}

func parse(data []byte) (value, error) {
	if !utf8.Valid(data) {
		return value{}, fail("geen geldige UTF-8")
	}
	if bytes.HasPrefix(data, []byte("\xef\xbb\xbf")) {
		return value{}, fail("BOM is niet toegestaan")
	}
	p := &parser{data: data}
	p.skipSpace()
	v, err := p.value(0)
	if err != nil {
		return value{}, err
	}
	p.skipSpace()
	if p.pos != len(p.data) {
		return value{}, fail("extra tekens na de JSON-waarde op positie %d", p.pos)
	}
	return v, nil
}

func (p *parser) skipSpace() {
	for p.pos < len(p.data) {
		switch p.data[p.pos] {
		case ' ', '\t', '\n', '\r':
			p.pos++
		default:
			return
		}
	}
}

func (p *parser) value(depth int) (value, error) {
	if depth > maxDepth {
		return value{}, fail("te diep genest (meer dan %d niveaus)", maxDepth)
	}
	if p.pos >= len(p.data) {
		return value{}, fail("onverwacht einde")
	}
	switch c := p.data[p.pos]; {
	case c == '{':
		return p.object(depth)
	case c == '[':
		return p.array(depth)
	case c == '"':
		s, err := p.string()
		return value{kind: kString, str: s}, err
	case c == 't':
		return value{kind: kBool, b: true}, p.literal("true")
	case c == 'f':
		return value{kind: kBool, b: false}, p.literal("false")
	case c == 'n':
		return value{kind: kNull}, p.literal("null")
	case c == '-' || (c >= '0' && c <= '9'):
		return p.number()
	default:
		return value{}, fail("onverwacht teken %q op positie %d", c, p.pos)
	}
}

func (p *parser) literal(word string) error {
	if !bytes.HasPrefix(p.data[p.pos:], []byte(word)) {
		return fail("ongeldige waarde op positie %d", p.pos)
	}
	p.pos += len(word)
	return nil
}

func (p *parser) object(depth int) (value, error) {
	p.pos++ // {
	v := value{kind: kObject, obj: map[string]value{}}
	p.skipSpace()
	if p.pos < len(p.data) && p.data[p.pos] == '}' {
		p.pos++
		return v, nil
	}
	for {
		p.skipSpace()
		if p.pos >= len(p.data) || p.data[p.pos] != '"' {
			return value{}, fail("sleutel verwacht op positie %d", p.pos)
		}
		key, err := p.string()
		if err != nil {
			return value{}, err
		}
		if _, dup := v.obj[key]; dup {
			return value{}, fail("sleutel %q komt dubbel voor", key)
		}
		p.skipSpace()
		if p.pos >= len(p.data) || p.data[p.pos] != ':' {
			return value{}, fail("':' verwacht op positie %d", p.pos)
		}
		p.pos++
		p.skipSpace()
		item, err := p.value(depth + 1)
		if err != nil {
			return value{}, err
		}
		v.obj[key] = item
		v.keyOrd = append(v.keyOrd, key)
		p.skipSpace()
		if p.pos >= len(p.data) {
			return value{}, fail("onverwacht einde in object")
		}
		if p.data[p.pos] == ',' {
			p.pos++
			continue
		}
		if p.data[p.pos] == '}' {
			p.pos++
			return v, nil
		}
		return value{}, fail("',' of '}' verwacht op positie %d", p.pos)
	}
}

func (p *parser) array(depth int) (value, error) {
	p.pos++ // [
	v := value{kind: kArray, arr: []value{}}
	p.skipSpace()
	if p.pos < len(p.data) && p.data[p.pos] == ']' {
		p.pos++
		return v, nil
	}
	for {
		p.skipSpace()
		item, err := p.value(depth + 1)
		if err != nil {
			return value{}, err
		}
		v.arr = append(v.arr, item)
		p.skipSpace()
		if p.pos >= len(p.data) {
			return value{}, fail("onverwacht einde in lijst")
		}
		if p.data[p.pos] == ',' {
			p.pos++
			continue
		}
		if p.data[p.pos] == ']' {
			p.pos++
			return v, nil
		}
		return value{}, fail("',' of ']' verwacht op positie %d", p.pos)
	}
}

func hexVal(c byte) (rune, bool) {
	switch {
	case c >= '0' && c <= '9':
		return rune(c - '0'), true
	case c >= 'a' && c <= 'f':
		return rune(c-'a') + 10, true
	case c >= 'A' && c <= 'F':
		return rune(c-'A') + 10, true
	}
	return 0, false
}

func (p *parser) hex4() (rune, error) {
	if p.pos+4 > len(p.data) {
		return 0, fail("onvolledige \\u-escape")
	}
	var r rune
	for i := 0; i < 4; i++ {
		h, ok := hexVal(p.data[p.pos+i])
		if !ok {
			return 0, fail("ongeldige \\u-escape op positie %d", p.pos)
		}
		r = r<<4 | h
	}
	p.pos += 4
	return r, nil
}

func (p *parser) string() (string, error) {
	p.pos++ // "
	var out []byte
	for {
		if p.pos >= len(p.data) {
			return "", fail("string niet afgesloten")
		}
		c := p.data[p.pos]
		switch {
		case c == '"':
			p.pos++
			return string(out), nil
		case c < 0x20:
			return "", fail("stuurteken in string op positie %d", p.pos)
		case c == '\\':
			p.pos++
			if p.pos >= len(p.data) {
				return "", fail("onvolledige escape")
			}
			e := p.data[p.pos]
			p.pos++
			switch e {
			case '"', '\\', '/':
				out = append(out, e)
			case 'b':
				out = append(out, '\b')
			case 'f':
				out = append(out, '\f')
			case 'n':
				out = append(out, '\n')
			case 'r':
				out = append(out, '\r')
			case 't':
				out = append(out, '\t')
			case 'u':
				r, err := p.hex4()
				if err != nil {
					return "", err
				}
				if utf16.IsSurrogate(r) {
					if r >= 0xDC00 || p.pos+6 > len(p.data) || p.data[p.pos] != '\\' || p.data[p.pos+1] != 'u' {
						return "", fail("losse surrogaat in \\u-escape")
					}
					p.pos += 2
					r2, err := p.hex4()
					if err != nil {
						return "", err
					}
					combined := utf16.DecodeRune(r, r2)
					if combined == utf8.RuneError {
						return "", fail("ongeldig surrogaatpaar")
					}
					r = combined
				}
				out = utf8.AppendRune(out, r)
			default:
				return "", fail("onbekende escape \\%c", e)
			}
		default:
			out = append(out, c)
			p.pos++
		}
	}
}

func (p *parser) number() (value, error) {
	start := p.pos
	isInt := true
	if p.data[p.pos] == '-' {
		p.pos++
	}
	digits := func() int {
		n := 0
		for p.pos < len(p.data) && p.data[p.pos] >= '0' && p.data[p.pos] <= '9' {
			p.pos++
			n++
		}
		return n
	}
	if p.pos >= len(p.data) {
		return value{}, fail("ongeldig getal")
	}
	if p.data[p.pos] == '0' {
		p.pos++
	} else if digits() == 0 {
		return value{}, fail("ongeldig getal op positie %d", start)
	}
	if p.pos < len(p.data) && p.data[p.pos] == '.' {
		isInt = false
		p.pos++
		if digits() == 0 {
			return value{}, fail("ongeldig getal op positie %d", start)
		}
	}
	if p.pos < len(p.data) && (p.data[p.pos] == 'e' || p.data[p.pos] == 'E') {
		isInt = false
		p.pos++
		if p.pos < len(p.data) && (p.data[p.pos] == '+' || p.data[p.pos] == '-') {
			p.pos++
		}
		if digits() == 0 {
			return value{}, fail("ongeldig getal op positie %d", start)
		}
	}
	text := string(p.data[start:p.pos])
	canon, err := canonicalNumber(text, isInt)
	if err != nil {
		return value{}, err
	}
	return value{kind: kNumber, str: canon}, nil
}

// canonicalNumber past de getalregels toe:
//   - gehele getallen (ook 1.0 of 1e2) worden decimaal zonder punt geschreven, binnen ±(2^53-1);
//   - andere getallen moeten 0,0001 <= |x| < 10^15 zijn en worden als kortste decimale
//     weergave zonder exponent geschreven (zoals Python repr() in dat bereik);
//   - -0 wordt 0.
func canonicalNumber(text string, isInt bool) (string, error) {
	if isInt {
		n, err := strconv.ParseInt(text, 10, 64)
		if err != nil || n > MaxSafeInteger || n < -MaxSafeInteger {
			return "", fail("geheel getal %s valt buiten ±(2^53-1)", text)
		}
		return strconv.FormatInt(n, 10), nil
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
		return "", fail("getal %s is niet weer te geven", text)
	}
	if f == math.Trunc(f) {
		if math.Abs(f) > MaxSafeInteger {
			return "", fail("geheel getal %s valt buiten ±(2^53-1)", text)
		}
		return strconv.FormatInt(int64(f), 10), nil
	}
	if a := math.Abs(f); a < 1e-4 || a >= 1e15 {
		return "", fail("getal %s valt buiten het toegestane bereik voor breuken", text)
	}
	return strconv.FormatFloat(f, 'f', -1, 64), nil
}

// --- schrijver --------------------------------------------------------------

const hexDigits = "0123456789abcdef"

func writeString(buf *bytes.Buffer, s string) {
	buf.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '"':
			buf.WriteString(`\"`)
		case '\\':
			buf.WriteString(`\\`)
		case '\b':
			buf.WriteString(`\b`)
		case '\f':
			buf.WriteString(`\f`)
		case '\n':
			buf.WriteString(`\n`)
		case '\r':
			buf.WriteString(`\r`)
		case '\t':
			buf.WriteString(`\t`)
		default:
			if c < 0x20 {
				buf.WriteString(`\u00`)
				buf.WriteByte(hexDigits[c>>4])
				buf.WriteByte(hexDigits[c&0xF])
			} else {
				// Alle andere tekens, ook niet-ASCII, gaan ongewijzigd als UTF-8 mee.
				buf.WriteByte(c)
			}
		}
	}
	buf.WriteByte('"')
}

func writeValue(buf *bytes.Buffer, v value) {
	switch v.kind {
	case kNull:
		buf.WriteString("null")
	case kBool:
		if v.b {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case kNumber:
		buf.WriteString(v.str)
	case kString:
		writeString(buf, v.str)
	case kArray:
		buf.WriteByte('[')
		for i, item := range v.arr {
			if i > 0 {
				buf.WriteByte(',')
			}
			writeValue(buf, item)
		}
		buf.WriteByte(']')
	case kObject:
		keys := make([]string, 0, len(v.obj))
		for k := range v.obj {
			keys = append(keys, k)
		}
		// Go vergelijkt strings per byte: dat is de volgorde van de UTF-8-bytes
		// en daarmee ook van de Unicode-codepunten (zoals Python sort_keys).
		sort.Strings(keys)
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			writeString(buf, k)
			buf.WriteByte(':')
			writeValue(buf, v.obj[k])
		}
		buf.WriteByte('}')
	}
}
