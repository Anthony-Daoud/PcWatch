package main

import (
	"encoding/json"
	"testing"
)

// Every alert must be on by default, and have exactly one switch that the app can change.
func TestEveryAlertHasItsOwnSwitch(t *testing.T) {
	def := defaultConfig()
	b, _ := json.Marshal(settingsOf(def))
	var all map[string]any
	json.Unmarshal(b, &all)
	owner := map[alertType]string{}
	for name, v := range all {
		if on, ok := v.(bool); !ok {
			continue
		} else if !on {
			t.Errorf("%s is off by default", name)
		}
		all[name] = false
		b, _ := json.Marshal(all)
		all[name] = true
		c, err := applySettings(def, b)
		if err != nil {
			t.Fatal(err)
		}
		off := 0
		for k := alertType(0); k < alertTypes; k++ {
			if !c.wanted(k) {
				off++
				if owner[k] != "" {
					t.Errorf("alert %d has two switches: %s and %s", k, owner[k], name)
				}
				owner[k] = name
			}
		}
		if want := 1; name == "commands" || name == "measure_fps" {
			if off != 0 {
				t.Errorf("%s is not an alert", name)
			}
		} else if off != want {
			t.Errorf("%s switches %d alerts", name, off)
		}
	}
	if len(owner) != int(alertTypes) {
		t.Errorf("only %d of %d alerts have a switch: %v", len(owner), alertTypes, owner)
	}
}

func TestEventAlert(t *testing.T) {
	for key, want := range map[string]alertType{"appgame.exe": aAppCrash, "login": aWrongPassword, "login-net": aWrongPassword, "gpu": aGPU,
		"power41": aErrors, "bsod": aErrors, "whea": aErrors, "disk7x": aErrors, "ntfs": aErrors, "live0x1": aErrors} {
		if eventAlert(key) != want {
			t.Error(key)
		}
	}
}
