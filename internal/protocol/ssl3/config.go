// Package ssl3 is a minimal SSL 3.0 server (RFC 6101) for EA ProtoSSL clients
// that predate TLS, such as Battlefield 2142's FESL client: RSA key exchange
// with RC4-128 and an MD5 or SHA-1 MAC, no resumption, no renegotiation.
// Clients that offer TLS can be handed to crypto/tls (Config.TLS). Ported
// from renwspy's pkg/protocol/sslv3; docs/games/bf2142/fesl.md#ssl-30.
package ssl3

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

// Cipher suites this package implements (RFC 6101 appendix A.6).
const (
	SuiteRC4MD5 uint16 = 0x0004 // SSL_RSA_WITH_RC4_128_MD5
	SuiteRC4SHA uint16 = 0x0005 // SSL_RSA_WITH_RC4_128_SHA
)

// Version is the protocol version this package speaks.
const Version uint16 = 0x0300

// Config is a server's certificate, key and policy. It must not change
// after the first connection uses it.
type Config struct {
	// Certificates is the chain in DER, leaf first, sent as given.
	Certificates [][]byte
	// Key is the leaf's RSA private key.
	Key *rsa.PrivateKey
	// CipherSuites limits the suites offered; nil allows both RC4 suites.
	// The client's order decides among them.
	CipherSuites []uint16
	// TLS, when set, serves clients whose hello offers TLS 1.0 or later
	// with crypto/tls; without it they are answered with SSL 3.0.
	TLS *tls.Config
	// Rand defaults to crypto/rand.Reader; Time to time.Now.
	Rand io.Reader
	Time func() time.Time
}

// LoadConfig reads a PEM certificate chain (leaf first) and a PEM RSA
// private key (PKCS #1 or PKCS #8) from files.
func LoadConfig(certFile, keyFile string) (*Config, error) {
	certPEM, err := os.ReadFile(certFile)
	if err != nil {
		return nil, fmt.Errorf("ssl3: certificate: %w", err)
	}
	keyPEM, err := os.ReadFile(keyFile)
	if err != nil {
		return nil, fmt.Errorf("ssl3: key: %w", err)
	}
	return NewConfig(certPEM, keyPEM)
}

// NewConfig parses a PEM certificate chain and RSA private key.
func NewConfig(certPEM, keyPEM []byte) (*Config, error) {
	cfg := &Config{}
	for rest := certPEM; ; {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type == "CERTIFICATE" {
			cfg.Certificates = append(cfg.Certificates, block.Bytes)
		}
	}
	if len(cfg.Certificates) == 0 {
		return nil, errors.New("ssl3: no CERTIFICATE block in the certificate file")
	}
	key, err := parseKey(keyPEM)
	if err != nil {
		return nil, err
	}
	cfg.Key = key
	// A leaf Go cannot parse is still sent as given; one it can parse must match the key.
	if leaf, err := x509.ParseCertificate(cfg.Certificates[0]); err == nil {
		pub, ok := leaf.PublicKey.(*rsa.PublicKey)
		if !ok || !pub.Equal(&key.PublicKey) {
			return nil, errors.New("ssl3: the private key does not match the certificate")
		}
	}
	return cfg, nil
}

func parseKey(keyPEM []byte) (*rsa.PrivateKey, error) {
	for rest := keyPEM; ; {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			return nil, errors.New("ssl3: no RSA private key block in the key file")
		}
		switch block.Type {
		case "RSA PRIVATE KEY":
			key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
			if err != nil {
				return nil, errors.New("ssl3: unreadable PKCS #1 private key")
			}
			return key, nil
		case "PRIVATE KEY":
			k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
			if err != nil {
				return nil, errors.New("ssl3: unreadable PKCS #8 private key")
			}
			key, ok := k.(*rsa.PrivateKey)
			if !ok {
				return nil, errors.New("ssl3: the private key is not an RSA key")
			}
			return key, nil
		}
	}
}

// TLSCertificate is the same chain and key for a crypto/tls Config.
func (c *Config) TLSCertificate() tls.Certificate {
	return tls.Certificate{Certificate: c.Certificates, PrivateKey: c.Key}
}

func (c *Config) rand() io.Reader {
	if c.Rand != nil {
		return c.Rand
	}
	return rand.Reader
}

func (c *Config) now() time.Time {
	if c.Time != nil {
		return c.Time()
	}
	return time.Now()
}

func (c *Config) supports(suite uint16) bool {
	if c.CipherSuites == nil {
		return suite == SuiteRC4MD5 || suite == SuiteRC4SHA
	}
	for _, s := range c.CipherSuites {
		if s == suite && (s == SuiteRC4MD5 || s == SuiteRC4SHA) {
			return true
		}
	}
	return false
}
