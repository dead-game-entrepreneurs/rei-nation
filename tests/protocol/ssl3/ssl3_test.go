package ssl3_test

import (
	"bytes"
	"crypto/rc4"
	"crypto/tls"
	"encoding/hex"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/ssl3"
	"github.com/dead-game-entrepreneurs/rei-nation/tests/support/ssl3test"
)

func seq(from, to byte) []byte {
	var b []byte
	for i := from; i < to; i++ {
		b = append(b, i)
	}
	return b
}

func unhex(t *testing.T, s string) []byte {
	b, err := hex.DecodeString(s)
	require.NoError(t, err)
	return b
}

// Known answers computed from the RFC 6101 formulas with Python's hashlib:
// pre-master 03 00 00..2d, client random 20..3f, server random 40..5f.
func TestKnownAnswers(t *testing.T) {
	pre := append([]byte{3, 0}, seq(0, 46)...)
	cr, sr := seq(0x20, 0x40), seq(0x40, 0x60)
	master := ssl3.MasterSecret(pre, cr, sr)
	require.Equal(t, "cd688e4a9a327775287ffd5f17319b03cb9d8f1d195f9f99c429728076213e38353b56b876fd92a83b7345d68ea435c4", hex.EncodeToString(master))
	require.Equal(t, "2801d773aae111c26f894db5c82d7e783e69e8b976470d899be259273539d2a13e36adaad823095bce4cd2322e9f119711d65ba11e77b3d2f9df78253bc85c9cffbe0434f45caca2",
		hex.EncodeToString(ssl3.KeyBlock(master, sr, cr, 72)))
	require.Equal(t, "94950b39f9a3179713092444e97c57958cf1ae0d", hex.EncodeToString(ssl3.MAC(ssl3.MACSHA1, seq(0, 20), 1, 23, []byte("hello"))))
	require.Equal(t, "2eedad2dd98fe257ce12ffdee5e0a44e", hex.EncodeToString(ssl3.MAC(ssl3.MACMD5, seq(0, 16), 1, 23, []byte("hello"))))
	msgs := []byte("handshake transcript")
	require.Equal(t, "c2e44eaf55c85d0d3fb8b51ee8ada130755a0490cec1406670303d48fb8382b04b474afa", hex.EncodeToString(ssl3.Finished(master, msgs, ssl3.SenderClient)))
	require.Equal(t, "a41432aeceb20b794b2e9c1cdeaa2c5276abc84fc88fb6e5f5db902902893693d5fa9eac", hex.EncodeToString(ssl3.Finished(master, msgs, ssl3.SenderServer)))

	// RC4-MD5 record body: RC4(key 00..0f, "TXN=Hello\n" + MAC(secret 10..1f, seq 0, type 23)).
	payload := []byte("TXN=Hello\n")
	body := append(append([]byte{}, payload...), ssl3.MAC(ssl3.MACMD5, seq(16, 32), 0, 23, payload)...)
	c, err := rc4.NewCipher(seq(0, 16))
	require.NoError(t, err)
	c.XORKeyStream(body, body)
	require.Equal(t, unhex(t, "bdc40ec40f8775a069d1dd1301a9fe540a95c24d2a35063f2e4e"), body)
}

func config(t *testing.T) *ssl3.Config {
	certPEM, keyPEM := ssl3test.KeyPair(t)
	cfg, err := ssl3.NewConfig(certPEM, keyPEM)
	require.NoError(t, err)
	return cfg
}

// serve accepts connections and echoes each through the SSL layer.
func serve(t *testing.T, cfg *ssl3.Config) (string, chan error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	sl := ssl3.NewListener(ln, cfg)
	errs := make(chan error, 8)
	go func() {
		for {
			c, err := sl.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				c.SetDeadline(time.Now().Add(5 * time.Second))
				_, err := io.Copy(c, c)
				errs <- err
			}()
		}
	}()
	return ln.Addr().String(), errs
}

func dial(t *testing.T, addr string) net.Conn {
	c, err := net.DialTimeout("tcp4", addr, 5*time.Second)
	require.NoError(t, err)
	c.SetDeadline(time.Now().Add(5 * time.Second))
	t.Cleanup(func() { c.Close() })
	return c
}

func TestRoundTrip(t *testing.T) {
	cfg := config(t)
	addr, _ := serve(t, cfg)
	cases := map[string]ssl3test.Options{
		"rc4-sha":        {},
		"rc4-md5":        {Suites: []uint16{ssl3.SuiteRC4MD5}},
		"client order":   {Suites: []uint16{0x000a, ssl3.SuiteRC4MD5, ssl3.SuiteRC4SHA}},
		"v2 hello":       {V2Hello: true},
		"length prefix":  {LengthPrefix: true},
		"tls 1.0 client": {Version: 0x0301},
	}
	for name, opts := range cases {
		t.Run(name, func(t *testing.T) {
			c, err := ssl3test.Dial(dial(t, addr), opts)
			require.NoError(t, err)
			want := ssl3.SuiteRC4SHA
			if opts.Suites != nil {
				want = ssl3.SuiteRC4MD5
			}
			require.Equal(t, want, c.Suite)
			for _, msg := range [][]byte{[]byte("TXN=Hello\n"), bytes.Repeat([]byte("x"), 16000)} {
				_, err = c.Write(msg)
				require.NoError(t, err)
				got := make([]byte, len(msg))
				_, err = io.ReadFull(c, got)
				require.NoError(t, err)
				require.Equal(t, msg, got)
			}
		})
	}
}

func TestServerFragmentsLargeWrites(t *testing.T) {
	cfg := config(t)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	big := bytes.Repeat([]byte("0123456789"), 4000)
	go func() {
		raw, err := ln.Accept()
		if err != nil {
			return
		}
		c := ssl3.Server(raw, cfg)
		defer c.Close()
		c.Write(big)
		c.Read(make([]byte, 1))
	}()
	c, err := ssl3test.Dial(dial(t, ln.Addr().String()), ssl3test.Options{})
	require.NoError(t, err)
	got := make([]byte, len(big))
	_, err = io.ReadFull(c, got)
	require.NoError(t, err)
	require.Equal(t, big, got)
}

func TestNoSharedSuite(t *testing.T) {
	cfg := config(t)
	addr, errs := serve(t, cfg)
	raw := dial(t, addr)
	_, err := ssl3test.Dial(raw, ssl3test.Options{Suites: []uint16{0x000a}})
	require.ErrorContains(t, err, "record type 21 during handshake (0228)") // fatal handshake_failure
	require.ErrorContains(t, <-errs, "no shared cipher suite")
}

func TestRenegotiationRefused(t *testing.T) {
	cfg := config(t)
	addr, errs := serve(t, cfg)
	c, err := ssl3test.Dial(dial(t, addr), ssl3test.Options{Suites: []uint16{ssl3.SuiteRC4MD5}})
	require.NoError(t, err)
	require.NoError(t, c.WriteRaw(22, []byte{1, 0, 0, 0}))
	require.ErrorContains(t, <-errs, "renegotiation")
}

func TestTamperedRecordIsRejected(t *testing.T) {
	cfg := config(t)
	addr, errs := serve(t, cfg)
	raw := dial(t, addr)
	_, err := ssl3test.Dial(raw, ssl3test.Options{})
	require.NoError(t, err)
	_, err = raw.Write(append([]byte{23, 3, 0, 0, 30}, bytes.Repeat([]byte{0x42}, 30)...))
	require.NoError(t, err)
	require.ErrorContains(t, <-errs, "bad record MAC")
}

func TestCloseNotify(t *testing.T) {
	cfg := config(t)
	addr, errs := serve(t, cfg)
	c, err := ssl3test.Dial(dial(t, addr), ssl3test.Options{})
	require.NoError(t, err)
	require.NoError(t, c.WriteRaw(21, []byte{1, 0}))
	require.NoError(t, <-errs) // io.Copy treats EOF as success
	_, err = c.Read(make([]byte, 1))
	require.ErrorIs(t, err, io.EOF)
}

func TestTLSClientsUseCryptoTLS(t *testing.T) {
	cfg := config(t)
	cfg.TLS = &tls.Config{Certificates: []tls.Certificate{cfg.TLSCertificate()}, MinVersion: tls.VersionTLS12}
	addr, _ := serve(t, cfg)
	c := tls.Client(dial(t, addr), &tls.Config{InsecureSkipVerify: true})
	_, err := c.Write([]byte("ping"))
	require.NoError(t, err)
	got := make([]byte, 4)
	_, err = io.ReadFull(c, got)
	require.NoError(t, err)
	require.Equal(t, "ping", string(got))
	require.GreaterOrEqual(t, c.ConnectionState().Version, uint16(tls.VersionTLS12))

	// An SSL 3.0 client on the same listener still gets SSL 3.0.
	s, err := ssl3test.Dial(dial(t, addr), ssl3test.Options{})
	require.NoError(t, err)
	_, err = s.Write([]byte("v3"))
	require.NoError(t, err)
}

// splitHello sends the client's first record as several, the first two bytes
// long, so the ClientHello's version arrives in a later record.
type splitHello struct {
	net.Conn
	done bool
}

func (c *splitHello) Write(b []byte) (int, error) {
	if c.done || len(b) < 5+6 || b[0] != 22 {
		return c.Conn.Write(b)
	}
	c.done = true
	n := 5 + (int(b[3])<<8 | int(b[4]))
	body, rest := b[5:n], b[n:]
	var out []byte
	for _, part := range [][]byte{body[:2], body[2:5], body[5:]} {
		out = append(out, 22, b[1], b[2], byte(len(part)>>8), byte(len(part)))
		out = append(out, part...)
	}
	if _, err := c.Conn.Write(append(out, rest...)); err != nil {
		return 0, err
	}
	return len(b), nil
}

func TestTLSClientHelloAcrossRecords(t *testing.T) {
	cfg := config(t)
	cfg.TLS = &tls.Config{Certificates: []tls.Certificate{cfg.TLSCertificate()}, MinVersion: tls.VersionTLS12}
	addr, _ := serve(t, cfg)
	c := tls.Client(&splitHello{Conn: dial(t, addr)}, &tls.Config{InsecureSkipVerify: true})
	_, err := c.Write([]byte("ping"))
	require.NoError(t, err)
	got := make([]byte, 4)
	_, err = io.ReadFull(c, got)
	require.NoError(t, err)
	require.Equal(t, "ping", string(got))
}

// Empty handshake records never complete a ClientHello; the server gives up
// after a few instead of buffering their headers for the whole deadline.
func TestEmptyHelloRecordsAreBounded(t *testing.T) {
	cfg := config(t)
	cfg.TLS = &tls.Config{Certificates: []tls.Certificate{cfg.TLSCertificate()}, MinVersion: tls.VersionTLS12}
	addr, _ := serve(t, cfg)
	conn := dial(t, addr)
	require.NoError(t, conn.SetDeadline(time.Now().Add(5*time.Second)))
	_, err := conn.Write(bytes.Repeat([]byte{22, 3, 1, 0, 0}, 64))
	require.NoError(t, err)
	reply, _ := io.ReadAll(conn)
	require.NotEmpty(t, reply, "a fatal alert, then the connection closes")
	require.Equal(t, byte(21), reply[0], "alert record")
}

func TestConfigRejectsMismatchedKey(t *testing.T) {
	certPEM, _ := ssl3test.KeyPair(t)
	_, otherKey := ssl3test.KeyPair(t)
	_, err := ssl3.NewConfig(certPEM, otherKey)
	require.ErrorContains(t, err, "does not match")
	_, err = ssl3.NewConfig(nil, otherKey)
	require.ErrorContains(t, err, "no CERTIFICATE")
}
