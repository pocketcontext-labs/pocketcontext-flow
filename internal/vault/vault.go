package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pocketcontext-labs/pocketcontext-flow/internal/store"
)

const keyFilename = ".vault.key"

// Vault encrypts in-app secrets and OAuth tokens using AES-256-GCM with a
// volume-local keyfile (mode 0600) that is deliberately excluded from portable backups.
type Vault struct {
	st   *store.Store
	aead cipher.AEAD
}

// Open loads or generates the volume-local 32-byte encryption key.
func Open(st *store.Store) (*Vault, error) {
	keyPath := filepath.Join(st.DataDir(), keyFilename)
	key, err := os.ReadFile(keyPath)
	if errors.Is(err, os.ErrNotExist) {
		key = make([]byte, 32)
		if _, err := io.ReadFull(rand.Reader, key); err != nil {
			return nil, fmt.Errorf("generate vault key: %w", err)
		}
		tmp := keyPath + ".tmp"
		if err := os.WriteFile(tmp, key, 0o600); err != nil {
			return nil, fmt.Errorf("write vault key: %w", err)
		}
		if err := os.Rename(tmp, keyPath); err != nil {
			_ = os.Remove(tmp)
			return nil, fmt.Errorf("install vault key: %w", err)
		}
	} else if err != nil {
		return nil, fmt.Errorf("read vault key: %w", err)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("invalid vault key length: %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Vault{st: st, aead: aead}, nil
}

func (v *Vault) Encrypt(aad string, plaintext []byte) ([]byte, error) {
	nonce := make([]byte, v.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	return v.aead.Seal(nonce, nonce, plaintext, []byte(aad)), nil
}

func (v *Vault) Decrypt(aad string, ciphertext []byte) ([]byte, error) {
	ns := v.aead.NonceSize()
	if len(ciphertext) < ns {
		return nil, errors.New("corrupt encrypted secret (try re-entering it in Setup)")
	}
	nonce, body := ciphertext[:ns], ciphertext[ns:]
	plain, err := v.aead.Open(nil, nonce, body, []byte(aad))
	if err != nil {
		return nil, errors.New("secret cannot be decrypted on this volume (re-enter it in Setup)")
	}
	return plain, nil
}

// SetSecret encrypts and saves an in-app secret (write-only for UI/API callers).
func (v *Vault) SetSecret(name, value string, now time.Time) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("secret name required")
	}
	if strings.TrimSpace(value) == "" {
		return "", errors.New("secret value cannot be empty")
	}
	ct, err := v.Encrypt("secret:"+name, []byte(value))
	if err != nil {
		return "", err
	}
	hint := MaskHint(value)
	if err := v.st.PutSecret(name, ct, hint, now); err != nil {
		return "", err
	}
	return hint, nil
}

// GetSecret returns the decrypted secret value for internal workflow execution only.
func (v *Vault) GetSecret(name string) (string, error) {
	row, err := v.st.GetSecret(name)
	if err != nil {
		return "", err
	}
	if row == nil {
		return "", fmt.Errorf("secret %q is not configured (add it in Setup)", name)
	}
	plain, err := v.Decrypt("secret:"+name, row.Ciphertext)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// DeleteSecret removes a stored secret.
func (v *Vault) DeleteSecret(name string) error {
	return v.st.DeleteSecret(name)
}

// MaskHint produces a non-sensitive visual hint for the Setup UI.
func MaskHint(value string) string {
	n := len(value)
	if n <= 8 {
		return "••••••••"
	}
	return "••••" + value[n-4:]
}
