package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/gofrs/flock"
	"github.com/zalando/go-keyring"
	"golang.org/x/crypto/argon2"
)

const (
	configVersion = 1
	keyringMode   = "keyring"
	passwordMode  = "password"
	keyringName   = "GitLab Artifact Loader"
	keySize       = 32
	saltSize      = 16
)

type uploadDefaults struct {
	BaseURL      string `json:"base_url"`
	URLTemplate  string `json:"url_template"`
	Project      string `json:"project"`
	Package      string `json:"package"`
	Version      string `json:"version"`
	Filename     string `json:"filename"`
	LocalFile    string `json:"local_file"`
	TokenName    string `json:"token_name"`
	AddToRelease bool   `json:"add_to_release"`
	ReleaseTag   string `json:"release_tag"`
	AssetName    string `json:"asset_name"`
}

type gitLabToken struct {
	Name   string `json:"name"`
	Origin string `json:"origin"`
	Value  string `json:"value"`
}

type diskConfig struct {
	Version  int            `json:"version"`
	Mode     string         `json:"mode"`
	KeyID    string         `json:"key_id,omitempty"`
	Salt     []byte         `json:"salt,omitempty"`
	Vault    []byte         `json:"vault"`
	Defaults uploadDefaults `json:"defaults"`
}

type configStore struct {
	path   string
	lock   *flock.Flock
	disk   diskConfig
	key    []byte
	tokens []gitLabToken
}

func openConfig(dir string) (*configStore, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	lock := flock.New(filepath.Join(dir, "config.lock"))
	locked, err := lock.TryLock()
	if err != nil {
		return nil, err
	}
	if !locked {
		return nil, errors.New("хранилище уже открыто в другом экземпляре приложения")
	}
	store := &configStore{path: filepath.Join(dir, "config.json"), lock: lock}
	if err := store.load(); err != nil {
		store.close()
		return nil, err
	}
	return store, nil
}

func (s *configStore) load() error {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, &s.disk); err != nil {
		return fmt.Errorf("чтение config.json: %w", err)
	}
	if s.disk.Version != configVersion {
		return fmt.Errorf("неподдерживаемая версия config.json (%d)", s.disk.Version)
	}
	if len(s.disk.Vault) < 28 {
		return errors.New("зашифрованное хранилище отсутствует или повреждено")
	}
	switch s.disk.Mode {
	case keyringMode:
		if s.disk.KeyID == "" {
			return errors.New("в config.json отсутствует идентификатор системного ключа")
		}
	case passwordMode:
		if len(s.disk.Salt) != saltSize {
			return errors.New("соль мастер-пароля отсутствует или повреждена")
		}
	default:
		return errors.New("неизвестный режим хранилища токенов")
	}
	return nil
}

func (s *configStore) close() {
	clear(s.key)
	s.lock.Unlock()
}

func (s *configStore) initialize(mode, password string) error {
	if s.disk.Version != 0 {
		return errors.New("хранилище уже создано")
	}
	disk := diskConfig{
		Version:  configVersion,
		Mode:     mode,
		Defaults: uploadDefaults{URLTemplate: defaultUploadTemplate},
	}
	var key []byte
	switch mode {
	case keyringMode:
		key = make([]byte, keySize)
		rand.Read(key)
		var id [16]byte
		rand.Read(id[:])
		disk.KeyID = base64.RawURLEncoding.EncodeToString(id[:])
		if err := keyring.Set(keyringName, disk.KeyID, base64.StdEncoding.EncodeToString(key)); err != nil {
			clear(key)
			return fmt.Errorf("системное хранилище недоступно: %w", err)
		}
	case passwordMode:
		disk.Salt = make([]byte, saltSize)
		rand.Read(disk.Salt)
		key = passwordKey(password, disk.Salt)
	default:
		return errors.New("выберите способ защиты токенов")
	}
	if err := s.write(disk, key, nil); err != nil {
		if disk.KeyID != "" {
			keyring.Delete(keyringName, disk.KeyID)
		}
		clear(key)
		return err
	}
	s.key = key
	return nil
}

func (s *configStore) unlock(password string) error {
	var key []byte
	if s.disk.Mode == keyringMode {
		secret, err := keyring.Get(keyringName, s.disk.KeyID)
		if err != nil {
			return fmt.Errorf("не удалось получить ключ из системного хранилища: %w", err)
		}
		key, err = base64.StdEncoding.DecodeString(secret)
		if err != nil || len(key) != keySize {
			clear(key)
			return errors.New("повреждён ключ в системном хранилище")
		}
	} else {
		key = passwordKey(password, s.disk.Salt)
	}
	aead, err := newVaultCipher(key)
	if err != nil {
		clear(key)
		return err
	}
	plain, err := aead.Open(nil, nil, s.disk.Vault, vaultContext(s.disk))
	if err != nil {
		clear(key)
		if s.disk.Mode == passwordMode {
			return errors.New("мастер-пароль неверен или хранилище повреждено")
		}
		return errors.New("не удалось расшифровать хранилище токенов")
	}
	defer clear(plain)
	var tokens []gitLabToken
	if err := json.Unmarshal(plain, &tokens); err != nil {
		clear(key)
		return fmt.Errorf("чтение хранилища токенов: %w", err)
	}
	s.key = key
	s.tokens = tokens
	return nil
}

func passwordKey(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(password), salt, 3, 64*1024, 2, keySize)
}

func newVaultCipher(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func vaultContext(disk diskConfig) []byte {
	return fmt.Appendf(nil, "gal vault %d %s %s %x", disk.Version, disk.Mode, disk.KeyID, disk.Salt)
}

func (s *configStore) save(defaults uploadDefaults, tokens []gitLabToken) error {
	disk := s.disk
	disk.Defaults = defaults
	return s.write(disk, s.key, tokens)
}

func (s *configStore) write(disk diskConfig, key []byte, tokens []gitLabToken) error {
	aead, err := newVaultCipher(key)
	if err != nil {
		return err
	}
	plain, err := json.Marshal(tokens)
	if err != nil {
		return err
	}
	defer clear(plain)
	disk.Vault = aead.Seal(nil, nil, plain, vaultContext(disk))
	data, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return err
	}
	if err := writeConfig(s.path, data); err != nil {
		return fmt.Errorf("сохранение config.json: %w", err)
	}
	s.disk = disk
	s.tokens = tokens
	return nil
}

func writeConfig(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".config-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if _, err := file.Write(append(data, '\n')); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
