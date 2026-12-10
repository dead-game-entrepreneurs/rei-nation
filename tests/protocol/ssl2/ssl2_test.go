package ssl2_test

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/ssl2"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/ssl2/ssl2test"
)

func TestHandshakeAndEncryptedEcho(t *testing.T) {
	certDER, key, err := ssl2.GenerateCertificate("fesl.ea.com")
	require.NoError(t, err)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	sln := ssl2.NewListener(ln, certDER, key, nil)
	go func() {
		conn, err := sln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 512)
		for {
			n, err := conn.Read(buf)
			if err != nil {
				return
			}
			if _, err := conn.Write(buf[:n]); err != nil {
				return
			}
		}
	}()

	raw, err := net.Dial("tcp4", ln.Addr().String())
	require.NoError(t, err)
	defer raw.Close()
	raw.SetDeadline(time.Now().Add(5 * time.Second))
	c, err := ssl2test.Dial(raw)
	require.NoError(t, err, "SSL 2.0 handshake")

	for _, msg := range []string{"hello world", "another encrypted line"} {
		_, err := c.Write([]byte(msg))
		require.NoError(t, err)
		got := make([]byte, len(msg))
		_, err = io.ReadFull(c, got)
		require.NoError(t, err)
		require.Equal(t, msg, string(got), "echo")
	}
}

func TestRejectsWrongCipher(t *testing.T) {
	certDER, key, err := ssl2.GenerateCertificate("fesl.ea.com")
	require.NoError(t, err)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	sln := ssl2.NewListener(ln, certDER, key, nil)
	errc := make(chan error, 1)
	acceptErr := make(chan error, 1)
	go func() {
		conn, err := sln.Accept()
		if err != nil {
			acceptErr <- err
			return
		}
		defer conn.Close()
		_, err = conn.Read(make([]byte, 1))
		errc <- err
	}()

	raw, err := net.Dial("tcp4", ln.Addr().String())
	require.NoError(t, err)
	defer raw.Close()
	// A ClientHello offering only a cipher the server does not implement.
	hello := []byte{1}
	hello = binary.BigEndian.AppendUint16(hello, 2)
	hello = binary.BigEndian.AppendUint16(hello, 3)
	hello = binary.BigEndian.AppendUint16(hello, 0)
	hello = binary.BigEndian.AppendUint16(hello, 16)
	hello = append(hello, 0x02, 0x00, 0x80) // SSL_CK_RC4_128_EXPORT40_WITH_MD5
	hello = append(hello, make([]byte, 16)...)
	// Plaintext SSL 2.0 record: two-byte header with the high bit set.
	record := binary.BigEndian.AppendUint16(nil, 0x8000|uint16(len(hello)))
	_, err = raw.Write(append(record, hello...))
	require.NoError(t, err)
	select {
	case err := <-acceptErr:
		require.FailNow(t, "accept failed", "%v", err)
	case err := <-errc:
		require.ErrorContains(t, err, "did not offer RC4-128-MD5", "want the unsupported-cipher rejection")
	case <-time.After(5 * time.Second):
		require.FailNow(t, "server did not reject the handshake")
	}
}

// The caller's read deadline must still bound the first application read after
// the lazy handshake replaces it.
func TestReadDeadlineSurvivesHandshake(t *testing.T) {
	certDER, key, err := ssl2.GenerateCertificate("fesl.ea.com")
	require.NoError(t, err)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	sln := ssl2.NewListener(ln, certDER, key, nil)
	errc := make(chan error, 1)
	go func() {
		conn, err := sln.Accept()
		if err != nil {
			errc <- err
			return
		}
		defer conn.Close()
		conn.SetReadDeadline(time.Now().Add(time.Second))
		_, err = conn.Read(make([]byte, 1))
		errc <- err
	}()
	raw, err := net.Dial("tcp4", ln.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { raw.Close() })
	raw.SetDeadline(time.Now().Add(5 * time.Second))
	_, err = ssl2test.Dial(raw)
	require.NoError(t, err, "SSL 2.0 handshake")
	select {
	case err := <-errc:
		var ne net.Error
		require.True(t, errors.As(err, &ne) && ne.Timeout(), "first read error = %v, want a timeout", err)
	case <-time.After(4 * time.Second):
		require.FailNow(t, "first read after the handshake had no deadline")
	}
}
