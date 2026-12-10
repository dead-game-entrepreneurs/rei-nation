// Package nascartest drives the NASCAR Thunder 2004 adapter over Aries TCP
// with synthetic clients and credentials.
package nascartest

import (
	"net"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
)

// Client is one synthetic Aries connection owned by a test.
type Client struct {
	t    testing.TB
	Conn net.Conn
}

// Dial connects to addr and closes the connection when the test ends.
func Dial(t testing.TB, addr string) Client {
	t.Helper()
	c, err := (&net.Dialer{Timeout: 3 * time.Second}).Dial("tcp4", addr)
	require.NoError(t, err)
	t.Cleanup(func() { c.Close() })
	return Client{t, c}
}

// Send writes one frame with the given fields.
func (c Client) Send(tag string, f map[string]string) {
	c.t.Helper()
	c.Conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	require.NoError(c.t, aries.Reply(tag, f).Write(c.Conn))
}

// Expect skips frames until one has tag (including any status code) and the
// given field values, and fails if none arrives within three seconds.
func (c Client) Expect(tag string, fields map[string]string) aries.Frame {
	c.t.Helper()
	c.Conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		f, err := aries.Read(c.Conn)
		require.NoError(c.t, err, "waiting for %s %v", tag, fields)
		name := f.Tag
		if f.Code != [4]byte{} {
			name += string(f.Code[:])
		}
		if name != tag {
			continue
		}
		got := f.Fields()
		matches := true
		for k, v := range fields {
			if actual, ok := got[k]; !ok || actual != v {
				matches = false
			}
		}
		if matches {
			return f
		}
	}
}

// EncodePassword finds a printable SSC2 encoding of password with the
// production decoder, since each byte uses a fixed permutation at its position.
func EncodePassword(t testing.TB, password string) string {
	t.Helper()
	var encoded []byte
	for i := range len(password) {
		for b := 32; b <= 127; b++ {
			candidate := append(encoded, byte(b))
			pw, err := aries.DecodePassword("~" + url.PathEscape(string(candidate)))
			if err == nil && string(pw) == password[:i+1] {
				encoded = candidate
				break
			}
		}
		require.Len(t, encoded, i+1, "could not encode fixture password")
	}
	return "~" + url.PathEscape(string(encoded))
}
