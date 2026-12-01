//go:build darwin && cgo

package smsmail

import (
	"os"
	"testing"
)

func TestRunnerKeychainRoundTrip(t *testing.T) {
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("requires a disposable macOS runner keychain")
	}
	vault := keychain{}
	id := randomID()
	const sample = "DJOneHub CI fixture"
	if err := vault.put(id, sample); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { vault.remove(id) })
	if got, err := vault.get(id); err != nil || got != sample {
		t.Fatal("keychain read failed", err)
	}
	vault.remove(id)
	if _, err := vault.get(id); err == nil {
		t.Fatal("removed credential still readable")
	}
}
