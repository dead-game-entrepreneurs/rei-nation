package bf2142

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"strings"
)

// stringCrypter seals saved logins (encryptedInfo) as upstream's core/SSL
// StringCrypter: RSA PKCS #1 v1.5 over the text and its NUL, then base64.
type stringCrypter struct{ key *rsa.PrivateKey }

// errCrypt reports a string that does not decrypt.
var errCrypt = errors.New("bf2142: encrypted string does not decrypt")

// loadStringCrypter reads a PEM RSA private key (PKCS #1 or PKCS #8).
func loadStringCrypter(path string) (*stringCrypter, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("bf2142: string crypter key: %w", err)
	}
	return newStringCrypter(b)
}

// newStringCrypter parses a PEM RSA private key.
func newStringCrypter(keyPEM []byte) (*stringCrypter, error) {
	for rest := keyPEM; ; {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			return nil, errors.New("bf2142: no RSA private key in the string crypter key")
		}
		switch block.Type {
		case "RSA PRIVATE KEY":
			k, err := x509.ParsePKCS1PrivateKey(block.Bytes)
			if err != nil {
				return nil, errors.New("bf2142: unreadable string crypter key")
			}
			return &stringCrypter{k}, nil
		case "PRIVATE KEY":
			k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
			rk, ok := k.(*rsa.PrivateKey)
			if err != nil || !ok {
				return nil, errors.New("bf2142: unreadable string crypter key")
			}
			return &stringCrypter{rk}, nil
		}
	}
}

// Encrypt seals s (which must fit the key, 116 bytes for 1024 bits).
func (c *stringCrypter) Encrypt(s string) (string, error) {
	out, err := rsa.EncryptPKCS1v15(rand.Reader, &c.key.PublicKey, append([]byte(s), 0))
	if err != nil {
		return "", fmt.Errorf("bf2142: encrypt: %w", err)
	}
	return base64.StdEncoding.EncodeToString(out), nil
}

// Decrypt opens a sealed string, up to its first NUL.
func (c *stringCrypter) Decrypt(s string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(strings.TrimSpace(s), "="))
	}
	if err != nil {
		return "", errCrypt
	}
	out, err := rsa.DecryptPKCS1v15(nil, c.key, raw)
	if err != nil {
		return "", errCrypt
	}
	text, _, _ := strings.Cut(string(out), "\x00")
	return text, nil
}
