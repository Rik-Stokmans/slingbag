// Command testvectors schrijft docs/protocol-testvectors.json: Ed25519-testvectoren
// voor het syncprotocol, zodat de Go-cloud en de Python-code op de Pi tegen precies
// dezelfde bytes testen.
//
//	go run ./cmd/testvectors -o ../../docs/protocol-testvectors.json
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/signing"
)

func main() {
	out := flag.String("o", "", "uitvoerbestand (leeg = standaarduitvoer)")
	flag.Parse()

	data, err := Render()
	if err != nil {
		fmt.Fprintln(os.Stderr, "testvectoren maken mislukt:", err)
		os.Exit(1)
	}
	if *out == "" {
		if _, err := os.Stdout.Write(data); err != nil {
			fmt.Fprintln(os.Stderr, "schrijven mislukt:", err)
			os.Exit(1)
		}
		return
	}
	if err := os.WriteFile(*out, data, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "schrijven mislukt:", err)
		os.Exit(1)
	}
}

// Render geeft de testvectoren als ingesprongen JSON met een afsluitende regelovergang.
func Render() ([]byte, error) {
	v, err := signing.BuildTestVectors()
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
