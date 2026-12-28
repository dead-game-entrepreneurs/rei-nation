// Package ssl3test is a small SSL 3.0 client for tests, written from
// RFC 6101 independently of internal/protocol/ssl3, and a generator of
// throwaway certificates.
package ssl3test

import (
	"bytes"
	"crypto/md5"
	"crypto/rand"
	"crypto/rc4"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"hash"
	"io"
	"math/big"
	"net"
	"testing"
	"time"
)

// KeyPair generates a 1024-bit RSA key and a self-signed certificate, both PEM.
func KeyPair(t testing.TB) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "ssl3.test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	return certPEM, keyPEM
}

// Options shape the client's hello.
type Options struct {
	// Suites defaults to RC4-SHA (0x0005) then RC4-MD5 (0x0004).
	Suites []uint16
	// Version is the hello's client_version, default 0x0300.
	Version uint16
	// V2Hello sends an SSL 2.0-compatible CLIENT-HELLO.
	V2Hello bool
	// LengthPrefix adds TLS's 2-byte length to the encrypted pre-master secret.
	LengthPrefix bool
}

// Conn is an established client connection.
type Conn struct {
	raw          net.Conn
	Suite        uint16
	Certificates [][]byte
	in, out      direction
	pending      []byte
}

type direction struct {
	c      *rc4.Cipher
	sha    bool
	secret []byte
	seq    uint64
}

func (d *direction) mac(typ byte, data []byte) []byte {
	h, n := md5.New, 48
	if d.sha {
		h, n = sha1.New, 40
	}
	return sslMAC(h, n, d.secret, d.seq, typ, data)
}

func sslMAC(h func() hash.Hash, n int, secret []byte, seq uint64, typ byte, data []byte) []byte {
	inner := h()
	inner.Write(secret)
	inner.Write(bytes.Repeat([]byte{0x36}, n))
	binary.Write(inner, binary.BigEndian, seq)
	inner.Write([]byte{typ, byte(len(data) >> 8), byte(len(data))})
	inner.Write(data)
	outer := h()
	outer.Write(secret)
	outer.Write(bytes.Repeat([]byte{0x5c}, n))
	outer.Write(inner.Sum(nil))
	return outer.Sum(nil)
}

func gen(secret, a, b []byte, n int) []byte {
	var out []byte
	for i := 0; len(out) < n; i++ {
		s := sha1.Sum(append(append(append(bytes.Repeat([]byte{byte('A' + i)}, i+1), secret...), a...), b...))
		m := md5.Sum(append(append([]byte{}, secret...), s[:]...))
		out = append(out, m[:]...)
	}
	return out[:n]
}

func finished(master, msgs []byte, sender string) []byte {
	part := func(h func() hash.Hash, n int) []byte {
		inner := h()
		inner.Write(msgs)
		inner.Write([]byte(sender))
		inner.Write(master)
		inner.Write(bytes.Repeat([]byte{0x36}, n))
		outer := h()
		outer.Write(master)
		outer.Write(bytes.Repeat([]byte{0x5c}, n))
		outer.Write(inner.Sum(nil))
		return outer.Sum(nil)
	}
	return append(part(md5.New, 48), part(sha1.New, 40)...)
}

// Dial performs the handshake over raw.
func Dial(raw net.Conn, opts Options) (*Conn, error) {
	if opts.Suites == nil {
		opts.Suites = []uint16{0x0005, 0x0004}
	}
	if opts.Version == 0 {
		opts.Version = 0x0300
	}
	c := &Conn{raw: raw}
	clientRandom := make([]byte, 32)
	rand.Read(clientRandom)
	var transcript []byte
	if opts.V2Hello {
		var specs []byte
		for _, s := range opts.Suites {
			specs = append(specs, 0, byte(s>>8), byte(s))
		}
		msg := []byte{1, byte(opts.Version >> 8), byte(opts.Version), byte(len(specs) >> 8), byte(len(specs)), 0, 0, 0, 32}
		msg = append(append(msg, specs...), clientRandom...)
		transcript = append(transcript, msg...)
		raw.Write(append([]byte{0x80 | byte(len(msg)>>8), byte(len(msg))}, msg...))
	} else {
		body := []byte{byte(opts.Version >> 8), byte(opts.Version)}
		body = append(append(body, clientRandom...), 0, byte(len(opts.Suites)*2>>8), byte(len(opts.Suites)*2))
		for _, s := range opts.Suites {
			body = append(body, byte(s>>8), byte(s))
		}
		body = append(body, 1, 0)
		msg := hsMsg(1, body)
		transcript = append(transcript, msg...)
		c.writeRecord(22, msg)
	}

	var hs []byte
	next := func() (byte, []byte, error) {
		for len(hs) < 4 || len(hs) < 4+int(hs[1])<<16+int(hs[2])<<8+int(hs[3]) {
			typ, p, err := c.readRecord()
			if err != nil {
				return 0, nil, err
			}
			if typ != 22 {
				return 0, nil, fmt.Errorf("ssl3test: record type %d during handshake (%x)", typ, p)
			}
			hs = append(hs, p...)
		}
		n := 4 + int(hs[1])<<16 + int(hs[2])<<8 + int(hs[3])
		msg := hs[:n]
		hs = hs[n:]
		transcript = append(transcript, msg...)
		return msg[0], msg[4:], nil
	}
	typ, sh, err := next()
	if err != nil || typ != 2 {
		return nil, fmt.Errorf("ssl3test: ServerHello: %v (type %d)", err, typ)
	}
	if binary.BigEndian.Uint16(sh) != 0x0300 {
		return nil, fmt.Errorf("ssl3test: server version %#x", binary.BigEndian.Uint16(sh))
	}
	serverRandom := sh[2:34]
	sid := int(sh[34])
	c.Suite = binary.BigEndian.Uint16(sh[35+sid:])
	typ, certs, err := next()
	if err != nil || typ != 11 {
		return nil, fmt.Errorf("ssl3test: Certificate: %v (type %d)", err, typ)
	}
	for b := certs[3:]; len(b) > 0; {
		n := int(b[0])<<16 | int(b[1])<<8 | int(b[2])
		c.Certificates = append(c.Certificates, b[3:3+n])
		b = b[3+n:]
	}
	if typ, _, err = next(); err != nil || typ != 14 {
		return nil, fmt.Errorf("ssl3test: ServerHelloDone: %v (type %d)", err, typ)
	}
	leaf, err := x509.ParseCertificate(c.Certificates[0])
	if err != nil {
		return nil, err
	}
	pre := make([]byte, 48)
	rand.Read(pre)
	pre[0], pre[1] = 3, 0
	enc, err := rsa.EncryptPKCS1v15(rand.Reader, leaf.PublicKey.(*rsa.PublicKey), pre)
	if err != nil {
		return nil, err
	}
	if opts.LengthPrefix {
		enc = append([]byte{byte(len(enc) >> 8), byte(len(enc))}, enc...)
	}
	cke := hsMsg(16, enc)
	transcript = append(transcript, cke...)
	c.writeRecord(22, cke)
	master := gen(pre, clientRandom, serverRandom, 48)
	ms := 16
	if c.Suite == 0x0005 {
		ms = 20
	}
	kb := gen(master, serverRandom, clientRandom, 2*ms+32)
	c.writeRecord(20, []byte{1})
	c.out.c, _ = rc4.NewCipher(kb[2*ms : 2*ms+16])
	c.out.sha, c.out.secret = ms == 20, kb[:ms]
	fin := hsMsg(20, finished(master, transcript, "CLNT"))
	transcript = append(transcript, fin...)
	c.writeRecord(22, fin)

	typ, _, err = c.readRecord()
	if err != nil || typ != 20 {
		return nil, fmt.Errorf("ssl3test: ChangeCipherSpec: %v (type %d)", err, typ)
	}
	c.in.c, _ = rc4.NewCipher(kb[2*ms+16 : 2*ms+32])
	c.in.sha, c.in.secret = ms == 20, kb[ms:2*ms]
	want := finished(master, transcript, "SRVR")
	typ, sf, err := next()
	if err != nil || typ != 20 {
		return nil, fmt.Errorf("ssl3test: Finished: %v (type %d)", err, typ)
	}
	if !bytes.Equal(sf, want) {
		return nil, errors.New("ssl3test: server Finished does not verify")
	}
	return c, nil
}

func hsMsg(typ byte, body []byte) []byte {
	return append([]byte{typ, byte(len(body) >> 16), byte(len(body) >> 8), byte(len(body))}, body...)
}

func (c *Conn) writeRecord(typ byte, data []byte) error {
	body := append([]byte{}, data...)
	if c.out.c != nil {
		body = append(body, c.out.mac(typ, data)...)
		c.out.c.XORKeyStream(body, body)
		c.out.seq++
	}
	_, err := c.raw.Write(append([]byte{typ, 3, 0, byte(len(body) >> 8), byte(len(body))}, body...))
	return err
}

// WriteRaw writes a record with the given type and plaintext.
func (c *Conn) WriteRaw(typ byte, data []byte) error { return c.writeRecord(typ, data) }

func (c *Conn) readRecord() (byte, []byte, error) {
	hdr := make([]byte, 5)
	if _, err := io.ReadFull(c.raw, hdr); err != nil {
		return 0, nil, err
	}
	body := make([]byte, int(hdr[3])<<8|int(hdr[4]))
	if _, err := io.ReadFull(c.raw, body); err != nil {
		return 0, nil, err
	}
	if c.in.c != nil {
		c.in.c.XORKeyStream(body, body)
		size := 16
		if c.in.sha {
			size = 20
		}
		n := len(body) - size
		if n < 0 || !bytes.Equal(c.in.mac(hdr[0], body[:n]), body[n:]) {
			return 0, nil, errors.New("ssl3test: bad record MAC")
		}
		c.in.seq++
		body = body[:n]
	}
	return hdr[0], body, nil
}

// ReadRecord returns the next record's type and plaintext.
func (c *Conn) ReadRecord() (byte, []byte, error) { return c.readRecord() }

// Read returns application data; an alert is returned as an error.
func (c *Conn) Read(b []byte) (int, error) {
	for len(c.pending) == 0 {
		typ, p, err := c.readRecord()
		if err != nil {
			return 0, err
		}
		if typ == 21 {
			if len(p) == 2 && p[1] == 0 {
				return 0, io.EOF
			}
			return 0, fmt.Errorf("ssl3test: alert %x", p)
		}
		if typ != 23 {
			return 0, fmt.Errorf("ssl3test: unexpected record type %d", typ)
		}
		c.pending = p
	}
	n := copy(b, c.pending)
	c.pending = c.pending[n:]
	return n, nil
}

// Write sends application data in one record (at most 16384 bytes).
func (c *Conn) Write(b []byte) (int, error) {
	if err := c.writeRecord(23, b); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (c *Conn) Close() error                       { return c.raw.Close() }
func (c *Conn) LocalAddr() net.Addr                { return c.raw.LocalAddr() }
func (c *Conn) RemoteAddr() net.Addr               { return c.raw.RemoteAddr() }
func (c *Conn) SetDeadline(t time.Time) error      { return c.raw.SetDeadline(t) }
func (c *Conn) SetReadDeadline(t time.Time) error  { return c.raw.SetReadDeadline(t) }
func (c *Conn) SetWriteDeadline(t time.Time) error { return c.raw.SetWriteDeadline(t) }
