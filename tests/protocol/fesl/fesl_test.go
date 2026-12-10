package fesl_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/fesl"
)

func TestDecodeRequest(t *testing.T) {
	// Synthetic fsys Hello: service, kind 0xc0 with sequence 1, size, body, NUL.
	body := "TXN=Hello\nclientString=gera\nclientPlatform=PS2\nfragmentSize=2048\n"
	wire := append([]byte("fsys\xc0\x00\x00\x01\x00\x00\x00\x00"), body...)
	wire = append(wire, 0)
	wire[11] = byte(len(wire))
	f, err := aries.Read(bytes.NewReader(wire))
	require.NoError(t, err)
	m := fesl.Decode(f)
	require.Equal(t, "fsys", m.Service, "decoded %+v", m)
	require.Equal(t, "Hello", m.TXN, "decoded %+v", m)
	require.Equal(t, byte(0xc0), m.Kind(), "decoded %+v", m)
	require.Equal(t, uint32(1), m.Sequence(), "decoded %+v", m)
	v, ok := m.Get("clientString")
	require.True(t, ok, "clientString missing")
	require.Equal(t, "gera", v)
	_, ok = m.Get("clientstring")
	require.False(t, ok, "field keys must keep their case")
}

func TestReplyEchoesCodeAndOrdersFields(t *testing.T) {
	req := fesl.Message{Service: "fsys", Code: 0xc0000007}
	var buf bytes.Buffer
	reply := fesl.Reply(req, "Hello",
		fesl.Field{Key: "theaterIp", Value: "192.0.2.10"}, fesl.Field{Key: "theaterPort", Value: "18041"})
	require.NoError(t, reply.Write(&buf))
	want := "fsys\xc0\x00\x00\x07\x00\x00\x00\x3eTXN=Hello\ntheaterIp=192.0.2.10\ntheaterPort=18041\n\x00"
	require.Equal(t, want, buf.String())
}
