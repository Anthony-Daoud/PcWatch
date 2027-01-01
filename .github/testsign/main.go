package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"

	"pcwatch/internal/link"
)

// A throwaway key for the test run. Real releases use sign/.
func main() {
	k := ed25519.NewKeyFromSeed([]byte("only-for-the-test-run-0123456789"))
	if len(os.Args) == 1 {
		fmt.Print(base64.StdEncoding.EncodeToString(k.Public().(ed25519.PublicKey)))
		return
	}
	b, _ := os.ReadFile(os.Args[1])
	h := sha256.Sum256(b)
	s := link.Signature{Version: os.Args[2], SHA256: hex.EncodeToString(h[:])}
	s.Sig = base64.StdEncoding.EncodeToString(ed25519.Sign(k, link.SignedText(s.Version, s.SHA256)))
	o, _ := json.Marshal(s)
	os.WriteFile(os.Args[1]+".sig", o, 0o644)
}
