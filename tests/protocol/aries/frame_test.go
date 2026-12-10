package aries_test

import (
	"bytes"
	"encoding/binary"
	"io"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/protocol/aries"
)

type oneByteReader struct{ io.Reader }

func (r oneByteReader) Read(p []byte) (int, error) {
	return r.Reader.Read(p[:min(1, len(p))])
}

func TestReadFragmentedAndCoalescedFrames(t *testing.T) {
	// Wire layout from the Java server: four command bytes, four status bytes,
	// big-endian total size, and an optional NUL-terminated body.
	wire := []byte("newsnew0\x00\x00\x00\x13NAME=0\x00@dir\x00\x00\x00\x00\x00\x00\x00\x0c")
	for _, fragmented := range []bool{true, false} {
		var r io.Reader = bytes.NewReader(wire)
		if fragmented {
			r = oneByteReader{r}
		}
		f, err := aries.Read(r)
		require.NoError(t, err, "news frame, fragmented=%v", fragmented)
		require.Equal(t, "news", f.Tag, "news frame, fragmented=%v", fragmented)
		require.Equal(t, "new0", string(f.Code[:]), "news frame, fragmented=%v", fragmented)
		require.Equal(t, "NAME=0", f.Body, "news frame, fragmented=%v", fragmented)
		f, err = aries.Read(r)
		require.NoError(t, err, "directory frame, fragmented=%v", fragmented)
		require.Equal(t, "@dir", f.Tag, "directory frame, fragmented=%v", fragmented)
		require.Empty(t, f.Body, "directory frame, fragmented=%v", fragmented)
	}
}

func TestFrameLimitsAndReplyLayout(t *testing.T) {
	for _, size := range []uint32{0, 11, aries.MaxFrame + 1, 0xffffffff} {
		header := []byte("@dir\x00\x00\x00\x00\x00\x00\x00\x00")
		binary.BigEndian.PutUint32(header[8:], size)
		_, err := aries.Read(bytes.NewReader(header))
		require.Error(t, err, "accepted size %d", size)
	}
	var buf bytes.Buffer
	require.NoError(t, aries.Reply("authimst", nil).Write(&buf))
	require.Equal(t, "authimst\x00\x00\x00\x0c", buf.String(), "error reply")
}

func TestDecodePassword(t *testing.T) {
	// Public synthetic vector from the upstream Java CryptSSC2Test.
	pw, err := aries.DecodePassword("\"~Kbx&4f|xq>a[zLz0Z%7f%25Rs9[He@ydyVb\"")
	require.NoError(t, err, "SSC2 vector failed")
	require.Equal(t, "pass", string(pw), "SSC2 vector failed")
	_, err = aries.DecodePassword("~%")
	require.Error(t, err, "accepted incomplete wire escape")
}
