package main

import (
	"bytes"
	"os"
	"slices"
	"testing"

	"github.com/zalando/go-keyring"
)

func TestVaultReopensInBothModes(t *testing.T) {
	keyring.MockInit()
	for _, mode := range []string{keyringMode, passwordMode} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			const password = "local test password"
			tokens := []gitLabToken{{Name: "test", Origin: "https://git.example.com:443", Value: "local-test-token"}}
			defaults := uploadDefaults{Project: "40", TokenName: tokens[0].Name}
			store, err := openConfig(dir)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.initialize(mode, password); err != nil {
				store.close()
				t.Fatal(err)
			}
			if err := store.save(defaults, tokens); err != nil {
				store.close()
				t.Fatal(err)
			}
			store.close()
			data, err := os.ReadFile(store.path)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(data, []byte(tokens[0].Value)) || bytes.Contains(data, []byte(password)) {
				t.Fatal("config.json contains a plaintext secret")
			}
			store, err = openConfig(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer store.close()
			if mode == passwordMode && store.unlock("incorrect password") == nil {
				t.Fatal("unlock accepted an incorrect password")
			}
			if err := store.unlock(password); err != nil {
				t.Fatal(err)
			}
			if store.disk.Defaults != defaults || !slices.Equal(store.tokens, tokens) {
				t.Fatal("tokens or defaults changed after reopening the vault")
			}
		})
	}
}
