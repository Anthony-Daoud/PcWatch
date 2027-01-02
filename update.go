package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"pcwatch/internal/link"
)

// updateKey is the public half of the key that signs releases (see sign/). /update installs
// nothing unless it's set and the signature fits. Everyone may know it; only its private half
// can make a valid update.
var updateKey = "xU54vCUgJVNjY0CVP4x9tPTAWDB2UP1YCtXZCbp0S+s="

// Variables only so that the test build can point them at its own server.
var (
	releasesURL = "https://api.github.com/repos/Anthony-Daoud/PcWatch/releases?per_page=10"
	assetPrefix = "https://github.com/Anthony-Daoud/PcWatch/"
)

const maxUpdate = 64 << 20

type release struct {
	Version  string
	Exe, Sig string // download addresses
}

// newestRelease picks the highest version that is published in full and has a signature.
func newestRelease(b []byte) (release, error) {
	var list []struct {
		Tag        string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
		Assets     []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(b, &list); err != nil {
		return release{}, errors.New("GitHub gave an unreadable answer")
	}
	var best release
	for _, r := range list {
		if r.Draft || r.Prerelease {
			continue
		}
		c := release{Version: strings.TrimPrefix(r.Tag, "v")}
		for _, a := range r.Assets {
			if !strings.HasPrefix(a.URL, assetPrefix) {
				continue
			}
			switch {
			case strings.HasSuffix(a.Name, ".exe"):
				c.Exe = a.URL
			case strings.HasSuffix(a.Name, ".sig"):
				c.Sig = a.URL
			}
		}
		if c.Exe != "" && c.Sig != "" && (best.Version == "" || link.Newer(c.Version, best.Version)) {
			best = c
		}
	}
	return best, nil
}

// checkUpdate accepts a file only if our key signed exactly this file, for exactly this version,
// and it is newer than what runs now. So an old version can't be passed off as an update.
func checkUpdate(key string, want, current string, exe, sigFile []byte) error {
	pub, err := base64.StdEncoding.DecodeString(key)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return errors.New("updates from Telegram aren't set up in this version")
	}
	var s link.Signature
	if err := json.Unmarshal(sigFile, &s); err != nil {
		return errors.New("the signature is unreadable")
	}
	sum := sha256.Sum256(exe)
	sig, err := base64.StdEncoding.DecodeString(s.Sig)
	switch {
	case err != nil || !ed25519.Verify(pub, link.SignedText(s.Version, s.SHA256), sig):
		return errors.New("the signature is wrong, so nothing was installed")
	case hex.EncodeToString(sum[:]) != s.SHA256:
		return errors.New("the download doesn't match its signature, so nothing was installed")
	case s.Version != want || !link.Newer(s.Version, current):
		return fmt.Errorf("the signed file is version %s, which isn't the update", s.Version)
	}
	return nil
}
