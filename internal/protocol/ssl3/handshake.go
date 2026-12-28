package ssl3

import (
	"bytes"
	"crypto/rsa"
	"crypto/subtle"
	"crypto/tls"
	"encoding/binary"
	"io"
)

// Handshake message types (RFC 6101 section 5.6).
const (
	msgClientHello       uint8 = 1
	msgServerHello       uint8 = 2
	msgCertificate       uint8 = 11
	msgServerHelloDone   uint8 = 14
	msgClientKeyExchange uint8 = 16
	msgFinished          uint8 = 20
)

type clientHello struct {
	version      uint16
	random       []byte
	suites       []uint16
	compressions []byte
}

// serverHandshake runs the full RSA handshake of RFC 6101 section 5.5
// (docs/games/bf2142/fesl.md#ssl-30 lists the messages).
func (c *Conn) serverHandshake() error {
	var transcript []byte
	hello, raw, err := c.readClientHello()
	if err != nil || c.tls != nil {
		return err
	}
	transcript = append(transcript, raw...)

	suite := uint16(0)
	for _, s := range hello.suites {
		if c.cfg.supports(s) {
			suite = s
			break
		}
	}
	if suite == 0 {
		return fail(alertHandshakeFailure, "no shared cipher suite")
	}
	if bytes.IndexByte(hello.compressions, 0) < 0 {
		return fail(alertHandshakeFailure, "client does not offer null compression")
	}
	mac := MACMD5
	if suite == SuiteRC4SHA {
		mac = MACSHA1
	}

	serverRandom := make([]byte, 32)
	if _, err := io.ReadFull(c.cfg.rand(), serverRandom); err != nil {
		return err
	}
	binary.BigEndian.PutUint32(serverRandom, uint32(c.cfg.now().Unix()))
	sessionID := make([]byte, 32)
	if _, err := io.ReadFull(c.cfg.rand(), sessionID); err != nil {
		return err
	}
	sh := binary.BigEndian.AppendUint16(nil, Version)
	sh = append(sh, serverRandom...)
	sh = append(sh, byte(len(sessionID)))
	sh = append(sh, sessionID...)
	sh = append(sh, byte(suite>>8), byte(suite), 0)
	var certs []byte
	for _, der := range c.cfg.Certificates {
		certs = appendUint24(certs, len(der))
		certs = append(certs, der...)
	}
	flight := handshakeMessage(msgServerHello, sh)
	flight = append(flight, handshakeMessage(msgCertificate, appendUint24(nil, len(certs)), certs)...)
	flight = append(flight, handshakeMessage(msgServerHelloDone, nil)...)
	transcript = append(transcript, flight...)
	c.out.mu.Lock()
	err = c.writeRecords(typeHandshake, flight)
	c.out.mu.Unlock()
	if err != nil {
		return err
	}

	typ, body, raw, err := c.readHandshake()
	if err != nil {
		return err
	}
	if typ != msgClientKeyExchange {
		return fail(alertUnexpectedMessage, "expected ClientKeyExchange, got message %d", typ)
	}
	transcript = append(transcript, raw...)
	modLen := c.cfg.Key.Size()
	// SSL 3.0 sends the bare RSA block; some clients add TLS's 2-byte length.
	if len(body) == modLen+2 && int(binary.BigEndian.Uint16(body)) == modLen {
		body = body[2:]
	}
	if len(body) != modLen {
		return fail(alertHandshakeFailure, "ClientKeyExchange of %d bytes", len(body))
	}
	preMaster := make([]byte, 48)
	if _, err := io.ReadFull(c.cfg.rand(), preMaster); err != nil {
		return err
	}
	// An invalid block leaves the random pre-master secret (Bleichenbacher countermeasure).
	if err := rsa.DecryptPKCS1v15SessionKey(nil, c.cfg.Key, body, preMaster); err != nil {
		return fail(alertHandshakeFailure, "ClientKeyExchange does not fit the key")
	}
	master := MasterSecret(preMaster, hello.random, serverRandom)
	ms := mac.Size()
	kb := KeyBlock(master, serverRandom, hello.random, 2*ms+32)
	clientMAC, serverMAC := kb[:ms], kb[ms:2*ms]
	clientKey, serverKey := kb[2*ms:2*ms+16], kb[2*ms+16:2*ms+32]

	if err := c.readChangeCipherSpec(); err != nil {
		return err
	}
	c.in.set(clientKey, clientMAC, mac)
	want := Finished(master, transcript, SenderClient)
	typ, body, raw, err = c.readHandshake()
	if err != nil {
		return err
	}
	if typ != msgFinished {
		return fail(alertUnexpectedMessage, "expected Finished, got message %d", typ)
	}
	if subtle.ConstantTimeCompare(body, want) != 1 {
		return fail(alertHandshakeFailure, "client Finished does not verify")
	}
	if len(c.hsBuf) != 0 {
		return fail(alertUnexpectedMessage, "data after client Finished")
	}
	transcript = append(transcript, raw...)

	c.out.mu.Lock()
	defer c.out.mu.Unlock()
	ccs := c.out.seal(typeChangeCipherSpec, []byte{1})
	c.out.set(serverKey, serverMAC, mac)
	fin := c.out.seal(typeHandshake, handshakeMessage(msgFinished, Finished(master, transcript, SenderServer)))
	if _, err := c.raw.Write(append(ccs, fin...)); err != nil {
		return err
	}
	c.suite = suite
	return nil
}

// maxHelloRecords bounds the records read to find a split ClientHello's version.
const maxHelloRecords = 8

// readClientHello reads an SSL 3.0 ClientHello or an SSL 2.0-compatible one,
// or hands a TLS client to crypto/tls when Config.TLS is set.
func (c *Conn) readClientHello() (*clientHello, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(c.r, hdr[:]); err != nil {
		return nil, nil, err
	}
	if hdr[0]&0x80 != 0 && hdr[2] == msgClientHello {
		return c.readV2Hello(hdr)
	}
	if hdr[0] != typeHandshake {
		return nil, nil, fail(alertUnexpectedMessage, "expected a handshake record, got type %d", hdr[0])
	}
	_, payload, err := c.readRecordBody(hdr)
	if err != nil {
		return nil, nil, err
	}
	prefix := append(hdr[:], payload...)
	// A ClientHello split across records: read on until its version is in, over
	// at most maxHelloRecords records (six one-byte records always suffice).
	for records := 1; c.cfg.TLS != nil && len(payload) < 6 && (len(payload) == 0 || payload[0] == msgClientHello); records++ {
		if records == maxHelloRecords {
			return nil, nil, fail(alertUnexpectedMessage, "ClientHello split over %d records", records)
		}
		var next [5]byte
		if _, err := io.ReadFull(c.r, next[:]); err != nil {
			return nil, nil, err
		}
		if next[0] != typeHandshake {
			return nil, nil, fail(alertUnexpectedMessage, "expected a handshake record, got type %d", next[0])
		}
		_, more, err := c.readRecordBody(next)
		if err != nil {
			return nil, nil, err
		}
		prefix = append(append(prefix, next[:]...), more...)
		payload = append(payload, more...)
	}
	if c.cfg.TLS != nil && len(payload) >= 6 && payload[0] == msgClientHello &&
		binary.BigEndian.Uint16(payload[4:6]) > Version {
		c.tls = tls.Server(&replayConn{Conn: c.raw, r: io.MultiReader(bytes.NewReader(prefix), c.r)}, c.cfg.TLS)
		return nil, nil, c.tls.Handshake()
	}
	c.hsBuf = payload
	mt, body, raw, err := c.readHandshake()
	if err != nil {
		return nil, nil, err
	}
	if mt != msgClientHello {
		return nil, nil, fail(alertUnexpectedMessage, "expected ClientHello, got message %d", mt)
	}
	h, ok := parseClientHello(body)
	if !ok {
		return nil, nil, fail(alertIllegalParameter, "malformed ClientHello")
	}
	if h.version < Version {
		return nil, nil, fail(alertHandshakeFailure, "client version %#04x is older than SSL 3.0", h.version)
	}
	return h, raw, nil
}

func parseClientHello(b []byte) (*clientHello, bool) {
	if len(b) < 2+32+1 {
		return nil, false
	}
	h := &clientHello{version: binary.BigEndian.Uint16(b), random: b[2:34]}
	b = b[34:]
	sid := int(b[0])
	if sid > 32 || len(b) < 1+sid+2 {
		return nil, false
	}
	b = b[1+sid:]
	n := int(binary.BigEndian.Uint16(b))
	if n < 2 || n%2 != 0 || len(b) < 2+n+1 {
		return nil, false
	}
	for i := 0; i < n; i += 2 {
		h.suites = append(h.suites, binary.BigEndian.Uint16(b[2+i:]))
	}
	b = b[2+n:]
	m := int(b[0])
	if m < 1 || len(b) < 1+m {
		return nil, false
	}
	h.compressions = b[1 : 1+m]
	return h, true // extensions after this are ignored
}

// readV2Hello parses an SSL 2.0-compatible CLIENT-HELLO (RFC 6101 appendix
// E.1); the transcript covers the message without its 2-byte header.
func (c *Conn) readV2Hello(hdr [5]byte) (*clientHello, []byte, error) {
	n := int(hdr[0]&0x7f)<<8 | int(hdr[1])
	if n < 9 {
		return nil, nil, fail(alertIllegalParameter, "short SSL 2.0 hello")
	}
	msg := make([]byte, n)
	copy(msg, hdr[2:])
	if _, err := io.ReadFull(c.r, msg[3:]); err != nil {
		return nil, nil, err
	}
	h := &clientHello{version: binary.BigEndian.Uint16(msg[1:3]), compressions: []byte{0}}
	specLen := int(binary.BigEndian.Uint16(msg[3:5]))
	sidLen := int(binary.BigEndian.Uint16(msg[5:7]))
	chLen := int(binary.BigEndian.Uint16(msg[7:9]))
	if specLen%3 != 0 || chLen < 16 || chLen > 32 || 9+specLen+sidLen+chLen != n {
		return nil, nil, fail(alertIllegalParameter, "malformed SSL 2.0 hello")
	}
	if h.version < Version {
		return nil, nil, fail(alertHandshakeFailure, "SSL 2.0 clients are not supported")
	}
	specs := msg[9 : 9+specLen]
	for i := 0; i < len(specs); i += 3 {
		if specs[i] == 0 {
			h.suites = append(h.suites, binary.BigEndian.Uint16(specs[i+1:]))
		}
	}
	h.random = make([]byte, 32)
	copy(h.random[32-chLen:], msg[9+specLen+sidLen:])
	return h, msg, nil
}

// readHandshake returns the next handshake message, its body and its raw
// bytes (header included) for the transcript.
func (c *Conn) readHandshake() (uint8, []byte, []byte, error) {
	for {
		if len(c.hsBuf) >= 4 {
			n := int(c.hsBuf[1])<<16 | int(c.hsBuf[2])<<8 | int(c.hsBuf[3])
			if n > 1<<16 {
				return 0, nil, nil, fail(alertIllegalParameter, "handshake message of %d bytes", n)
			}
			if len(c.hsBuf) >= 4+n {
				raw := c.hsBuf[:4+n]
				c.hsBuf = c.hsBuf[4+n:]
				return raw[0], raw[4:], raw, nil
			}
		}
		typ, payload, err := c.readRecord()
		if err != nil {
			return 0, nil, nil, err
		}
		switch typ {
		case typeHandshake:
			c.hsBuf = append(c.hsBuf, payload...)
		case typeAlert:
			if err := alertReceived(payload); err != nil {
				return 0, nil, nil, err
			}
		default:
			return 0, nil, nil, fail(alertUnexpectedMessage, "unexpected record type %d during the handshake", typ)
		}
	}
}

func (c *Conn) readChangeCipherSpec() error {
	if len(c.hsBuf) != 0 {
		return fail(alertUnexpectedMessage, "handshake data before ChangeCipherSpec")
	}
	for {
		typ, payload, err := c.readRecord()
		if err != nil {
			return err
		}
		switch {
		case typ == typeChangeCipherSpec && len(payload) == 1 && payload[0] == 1:
			return nil
		case typ == typeAlert:
			if err := alertReceived(payload); err != nil {
				return err
			}
		default:
			return fail(alertUnexpectedMessage, "expected ChangeCipherSpec, got record type %d", typ)
		}
	}
}

func handshakeMessage(typ uint8, parts ...[]byte) []byte {
	n := 0
	for _, p := range parts {
		n += len(p)
	}
	out := appendUint24([]byte{typ}, n)
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func appendUint24(b []byte, n int) []byte {
	return append(b, byte(n>>16), byte(n>>8), byte(n))
}
