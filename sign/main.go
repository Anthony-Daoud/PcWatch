// Command sign makes the .sig file that /update needs. Run it on your own PC and never share its
// key: whoever has it can make updates that your PC installs by itself.
package main

import (
	"bufio"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"pcwatch/internal/link"
)

func main() {
	in := bufio.NewReader(os.Stdin)
	ask := func(q string) string {
		fmt.Print(q + " ")
		s, _ := in.ReadString('\n')
		return strings.Trim(strings.TrimSpace(s), `"`)
	}
	err := run(ask)
	if err != nil {
		fmt.Println("\nERROR:", err)
	}
	ask("\nPress Enter to close.")
	if err != nil {
		os.Exit(1)
	}
}

func run(ask func(string) string) error {
	dir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	file := filepath.Join(dir, "PCWatch Sign", "private.key")
	sealed, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		_, k, err := ed25519.GenerateKey(nil)
		if err != nil {
			return err
		}
		if sealed, err = protect(k.Seed()); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(file, sealed, 0o600); err != nil {
			return err
		}
		fmt.Println("A new signing key was made. It is encrypted for your Windows account, in", file)
	} else if err != nil {
		return err
	}
	seed, err := unprotect(sealed)
	if err != nil || len(seed) != ed25519.SeedSize {
		return errors.New("the key can't be opened by this Windows account")
	}
	key := ed25519.NewKeyFromSeed(seed)
	fmt.Println("\nPublic key (safe to share, it goes into PCWatch):\n\n  " + base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)))
	exe := ask("\nDrag the .exe to sign here and press Enter (or only Enter to stop):")
	if exe == "" {
		return nil
	}
	b, err := os.ReadFile(exe)
	if err != nil {
		return err
	}
	version := strings.TrimPrefix(ask("Its version, e.g. 2.2.0:"), "v")
	if !regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`).MatchString(version) {
		return errors.New("a version looks like 2.2.0")
	}
	h := sha256.Sum256(b)
	s := link.Signature{Version: version, SHA256: hex.EncodeToString(h[:])}
	s.Sig = base64.StdEncoding.EncodeToString(ed25519.Sign(key, link.SignedText(s.Version, s.SHA256)))
	out, _ := json.Marshal(s)
	if err := os.WriteFile(exe+".sig", out, 0o644); err != nil {
		return err
	}
	fmt.Println("\nDone. Attach both files to the release:\n  " + exe + "\n  " + exe + ".sig")
	return nil
}
