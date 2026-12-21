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
	keySalt       = "saltysalt"
	keyIterations = 1003
	keyLength     = 16
	schemePrefix  = "v10"
)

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

func deriveKey(password []byte) ([]byte, error) {
	key, err := pbkdf2.Key(sha1.New, string(password), []byte(keySalt), keyIterations, keyLength)
	if err != nil {
		return nil, fmt.Errorf("derive Chrome's cookie key: %w", err)
	}
	return key, nil
}

// decrypt returns the plain value of one encrypted cookie. Newer Chrome
// versions put the SHA-256 of the host before the value; it is removed.
func decrypt(key []byte, host string, encrypted []byte) (string, error) {
	data, ok := bytes.CutPrefix(encrypted, []byte(schemePrefix))
	if !ok {
		return "", errors.New("unknown encryption scheme")
	}
	if len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return "", errors.New("malformed encrypted value")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	plain := make([]byte, len(data))
	cipher.NewCBCDecrypter(block, bytes.Repeat([]byte(" "), aes.BlockSize)).CryptBlocks(plain, data)
	pad := int(plain[len(plain)-1])
	if pad == 0 || pad > aes.BlockSize || !bytes.HasSuffix(plain, bytes.Repeat([]byte{byte(pad)}, pad)) {
		return "", errors.New("wrong key")
	}
	plain = plain[:len(plain)-pad]
	hostHash := sha256.Sum256([]byte(host))
	return string(bytes.TrimPrefix(plain, hostHash[:])), nil
}
