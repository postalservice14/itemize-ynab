package chrome

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/sha1" //nolint:gosec // Chrome's own key derivation
	"crypto/sha256"
	"errors"
	"fmt"
	"os/exec"
	"time"
)

// Chrome's macOS cookie encryption parameters (os_crypt).
const (
	keyIterations = 1003
	keyLength     = 16
	schemeLength  = 3
)

// schemeSalts is the key derivation salt by encryption scheme, the prefix of an
// encrypted value. On macOS Chrome uses v10 in its default data directory and,
// since version 158, v11 in any other.
var schemeSalts = map[string]string{"v10": "saltysalt", "v11": "pepper"}

// errDecrypt marks a cookie that cannot be decrypted; trying again cannot help.
var errDecrypt = errors.New("cannot decrypt")

// keychainTimeout bounds the wait for the macOS permission prompt, so an
// unattended run does not hang on it.
const keychainTimeout = 2 * time.Minute

// keychainPassword reads Chrome's cookie password from the login keychain.
// macOS asks the user for permission.
func keychainPassword(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, keychainTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/security",
		"find-generic-password", "-w", "-a", "Chrome", "-s", "Chrome Safe Storage").Output()
	if err != nil {
		return nil, fmt.Errorf("read \"Chrome Safe Storage\" from the keychain (allow the macOS prompt): %w", err)
	}
	return bytes.TrimRight(out, "\n"), nil
}

func deriveKey(password []byte, salt string) ([]byte, error) {
	key, err := pbkdf2.Key(sha1.New, string(password), []byte(salt), keyIterations, keyLength)
	if err != nil {
		return nil, fmt.Errorf("derive Chrome's cookie key: %w", err)
	}
	return key, nil
}

// decrypter decrypts cookie values, deriving each scheme's key once.
type decrypter struct {
	password []byte
	keys     map[string][]byte
}

func newDecrypter(password []byte) *decrypter {
	return &decrypter{password: password, keys: map[string][]byte{}}
}

func (d *decrypter) key(scheme string) ([]byte, error) {
	if key, ok := d.keys[scheme]; ok {
		return key, nil
	}
	salt, ok := schemeSalts[scheme]
	if !ok {
		return nil, fmt.Errorf("%w: unknown encryption scheme", errDecrypt)
	}
	key, err := deriveKey(d.password, salt)
	if err != nil {
		return nil, err
	}
	d.keys[scheme] = key
	return key, nil
}

// decrypt returns the plain value of one encrypted cookie. Newer Chrome
// versions put the SHA-256 of the host before the value; it is removed.
func (d *decrypter) decrypt(host string, encrypted []byte) (string, error) {
	if len(encrypted) < schemeLength {
		return "", fmt.Errorf("%w: malformed encrypted value", errDecrypt)
	}
	key, err := d.key(string(encrypted[:schemeLength]))
	if err != nil {
		return "", err
	}
	data := encrypted[schemeLength:]
	if len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return "", fmt.Errorf("%w: malformed encrypted value", errDecrypt)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	plain := make([]byte, len(data))
	cipher.NewCBCDecrypter(block, bytes.Repeat([]byte(" "), aes.BlockSize)).CryptBlocks(plain, data)
	pad := int(plain[len(plain)-1])
	if pad == 0 || pad > aes.BlockSize || !bytes.HasSuffix(plain, bytes.Repeat([]byte{byte(pad)}, pad)) {
		return "", fmt.Errorf("%w: wrong key", errDecrypt)
	}
	plain = plain[:len(plain)-pad]
	hostHash := sha256.Sum256([]byte(host))
	return string(bytes.TrimPrefix(plain, hostHash[:])), nil
}
