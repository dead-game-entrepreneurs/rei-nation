package ssl3

import (
	"bufio"
	"crypto/rc4"
	"crypto/subtle"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

// Record content types (RFC 6101 section 5.2.1).
const (
	typeChangeCipherSpec uint8 = 20
	typeAlert            uint8 = 21
	typeHandshake        uint8 = 22
	typeApplicationData  uint8 = 23
)

// Alert descriptions (RFC 6101 section 5.4.2).
const (
	alertCloseNotify       uint8 = 0
	alertUnexpectedMessage uint8 = 10
	alertBadRecordMAC      uint8 = 20
	alertHandshakeFailure  uint8 = 40
	alertIllegalParameter  uint8 = 47
)

const (
	maxPlaintext  = 1 << 14
	maxCiphertext = maxPlaintext + 2048
)

// AlertError is a fatal alert sent to or received from the peer.
type AlertError struct {
	Description uint8
	Received    bool
	Reason      string
}

func (e *AlertError) Error() string {
	if e.Received {
		return fmt.Sprintf("ssl3: peer sent alert %d", e.Description)
	}
	return "ssl3: " + e.Reason
}

func fail(desc uint8, format string, args ...any) error {
	return &AlertError{Description: desc, Reason: fmt.Sprintf(format, args...)}
}

// halfConn is one direction's cipher state.
type halfConn struct {
	mu     sync.Mutex
	cipher *rc4.Cipher
	mac    MACAlgorithm
	secret []byte
	seq    uint64
}

func (h *halfConn) set(key, secret []byte, mac MACAlgorithm) {
	h.cipher, _ = rc4.NewCipher(key)
	h.secret, h.mac, h.seq = secret, mac, 0
}

// seal frames one record; payload is at most maxPlaintext bytes.
func (h *halfConn) seal(typ uint8, payload []byte) []byte {
	size := len(payload)
	if h.cipher != nil {
		size += h.mac.Size()
	}
	rec := make([]byte, 5, 5+size)
	rec[0] = typ
	binary.BigEndian.PutUint16(rec[1:3], Version)
	binary.BigEndian.PutUint16(rec[3:5], uint16(size))
	rec = append(rec, payload...)
	if h.cipher != nil {
		rec = append(rec, MAC(h.mac, h.secret, h.seq, typ, payload)...)
		h.cipher.XORKeyStream(rec[5:], rec[5:])
		h.seq++
	}
	return rec
}

// open decrypts and authenticates a record body in place.
func (h *halfConn) open(typ uint8, body []byte) ([]byte, error) {
	if h.cipher == nil {
		return body, nil
	}
	h.cipher.XORKeyStream(body, body)
	n := len(body) - h.mac.Size()
	if n < 0 {
		return nil, fail(alertBadRecordMAC, "record shorter than its MAC")
	}
	want := MAC(h.mac, h.secret, h.seq, typ, body[:n])
	if subtle.ConstantTimeCompare(want, body[n:]) != 1 {
		return nil, fail(alertBadRecordMAC, "bad record MAC")
	}
	h.seq++
	return body[:n], nil
}

// Conn is a server-side SSL 3.0 connection. The handshake runs on the first
// Read or Write; Read and Write may be called concurrently.
type Conn struct {
	raw net.Conn
	r   *bufio.Reader
	cfg *Config

	hsMu   sync.Mutex
	hsDone bool
	hsErr  error
	suite  uint16
	tls    *tls.Conn

	in      halfConn
	out     halfConn
	input   []byte
	hsBuf   []byte
	readErr error
}

// Server wraps a raw connection accepted by a listener.
func Server(raw net.Conn, cfg *Config) *Conn {
	return &Conn{raw: raw, r: bufio.NewReaderSize(raw, 4096), cfg: cfg}
}

// NewListener wraps every accepted connection with Server.
func NewListener(inner net.Listener, cfg *Config) net.Listener {
	return &listener{Listener: inner, cfg: cfg}
}

type listener struct {
	net.Listener
	cfg *Config
}

func (l *listener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return Server(c, l.cfg), nil
}

// Handshake runs the handshake if it has not run yet.
func (c *Conn) Handshake() error {
	c.hsMu.Lock()
	defer c.hsMu.Unlock()
	if !c.hsDone {
		c.hsErr = c.serverHandshake()
		c.hsDone = true
		var alert *AlertError
		if errors.As(c.hsErr, &alert) && !alert.Received {
			c.sendAlert(alert.Description)
		}
	}
	return c.hsErr
}

// CipherSuite is the negotiated suite (a TLS suite when handed to crypto/tls).
func (c *Conn) CipherSuite() uint16 {
	c.hsMu.Lock()
	defer c.hsMu.Unlock()
	if c.tls != nil {
		return c.tls.ConnectionState().CipherSuite
	}
	return c.suite
}

// Version is the negotiated protocol version, 0 before the handshake.
func (c *Conn) Version() uint16 {
	c.hsMu.Lock()
	defer c.hsMu.Unlock()
	switch {
	case c.tls != nil:
		return c.tls.ConnectionState().Version
	case c.hsDone && c.hsErr == nil:
		return Version
	}
	return 0
}

func (c *Conn) Read(b []byte) (int, error) {
	if err := c.Handshake(); err != nil {
		return 0, err
	}
	if c.tls != nil {
		return c.tls.Read(b)
	}
	c.in.mu.Lock()
	defer c.in.mu.Unlock()
	for len(c.input) == 0 {
		if c.readErr != nil {
			return 0, c.readErr
		}
		typ, payload, err := c.readRecord()
		switch {
		case err != nil:
			c.readErr = err
		case typ == typeApplicationData:
			c.input = payload
		case typ == typeAlert:
			c.readErr = alertReceived(payload)
		case typ == typeHandshake:
			c.readErr = fail(alertHandshakeFailure, "renegotiation is not supported")
		default:
			c.readErr = fail(alertUnexpectedMessage, "unexpected record type %d", typ)
		}
		var alert *AlertError
		if errors.As(c.readErr, &alert) && !alert.Received {
			c.sendAlert(alert.Description)
		}
	}
	n := copy(b, c.input)
	c.input = c.input[n:]
	return n, nil
}

func (c *Conn) Write(b []byte) (int, error) {
	if err := c.Handshake(); err != nil {
		return 0, err
	}
	if c.tls != nil {
		return c.tls.Write(b)
	}
	c.out.mu.Lock()
	defer c.out.mu.Unlock()
	if err := c.writeRecords(typeApplicationData, b); err != nil {
		return 0, err
	}
	return len(b), nil
}

// Close sends close_notify when the writer is idle, then closes the socket.
func (c *Conn) Close() error {
	if c.hsMu.TryLock() {
		done, t := c.hsDone && c.hsErr == nil, c.tls
		c.hsMu.Unlock()
		if t != nil {
			return t.Close()
		}
		if done && c.out.mu.TryLock() {
			c.raw.SetWriteDeadline(time.Now().Add(time.Second))
			c.raw.Write(c.out.seal(typeAlert, []byte{1, alertCloseNotify}))
			c.out.mu.Unlock()
		}
	}
	return c.raw.Close()
}

func (c *Conn) LocalAddr() net.Addr                { return c.raw.LocalAddr() }
func (c *Conn) RemoteAddr() net.Addr               { return c.raw.RemoteAddr() }
func (c *Conn) SetDeadline(t time.Time) error      { return c.raw.SetDeadline(t) }
func (c *Conn) SetReadDeadline(t time.Time) error  { return c.raw.SetReadDeadline(t) }
func (c *Conn) SetWriteDeadline(t time.Time) error { return c.raw.SetWriteDeadline(t) }

// alertReceived is the error for a received alert; nil for a warning other
// than close_notify, which is ignored.
func alertReceived(payload []byte) error {
	switch {
	case len(payload) != 2:
		return fail(alertIllegalParameter, "malformed alert")
	case payload[1] == alertCloseNotify:
		return io.EOF
	case payload[0] == 1:
		return nil
	}
	return &AlertError{Description: payload[1], Received: true}
}

// writeRecords fragments data into records; the caller holds out.mu.
func (c *Conn) writeRecords(typ uint8, data []byte) error {
	var buf []byte
	for len(data) > 0 || buf == nil {
		n := min(len(data), maxPlaintext)
		buf = append(buf, c.out.seal(typ, data[:n])...)
		data = data[n:]
	}
	_, err := c.raw.Write(buf)
	return err
}

// sendAlert sends a fatal alert, best effort.
func (c *Conn) sendAlert(desc uint8) {
	if !c.out.mu.TryLock() {
		return
	}
	defer c.out.mu.Unlock()
	c.raw.SetWriteDeadline(time.Now().Add(time.Second))
	c.raw.Write(c.out.seal(typeAlert, []byte{2, desc}))
	c.raw.SetWriteDeadline(time.Time{})
}

// readRecord reads, decrypts and authenticates one record.
func (c *Conn) readRecord() (uint8, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(c.r, hdr[:]); err != nil {
		return 0, nil, err
	}
	return c.readRecordBody(hdr)
}

func (c *Conn) readRecordBody(hdr [5]byte) (uint8, []byte, error) {
	if hdr[1] != 3 {
		return 0, nil, fail(alertIllegalParameter, "record version %d.%d", hdr[1], hdr[2])
	}
	n := int(binary.BigEndian.Uint16(hdr[3:5]))
	if n > maxCiphertext {
		return 0, nil, fail(alertIllegalParameter, "record of %d bytes", n)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(c.r, body); err != nil {
		return 0, nil, err
	}
	payload, err := c.in.open(hdr[0], body)
	if err != nil {
		return 0, nil, err
	}
	if len(payload) > maxPlaintext {
		return 0, nil, fail(alertIllegalParameter, "plaintext of %d bytes", len(payload))
	}
	return hdr[0], payload, nil
}

// replayConn serves bytes already read before the rest of the socket.
type replayConn struct {
	net.Conn
	r io.Reader
}

func (c *replayConn) Read(b []byte) (int, error) { return c.r.Read(b) }
