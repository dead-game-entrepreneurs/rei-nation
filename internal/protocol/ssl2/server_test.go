package ssl2

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPS2HandshakeAndAriesStream(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	left, right := net.Pipe()
	t.Cleanup(func() { left.Close(); right.Close() })
	require.NoError(t, right.SetDeadline(time.Now().Add(5*time.Second)))
	serverDone := make(chan error, 1)
	want := bytes.Repeat([]byte("Aries"), 14000)
	cert := []byte("synthetic RSA certificate bytes")
	go func() {
		conn, err := (&Server{cert: cert, key: key}).Accept(left)
		if err == nil {
			buf := make([]byte, len(want))
			if _, err = io.ReadFull(conn, buf); err == nil {
				_, err = conn.Write(buf)
			}
		}
		serverDone <- err
	}()
	client := &stream{Conn: right}
	challenge := []byte("abcdef0123456789")
	require.NoError(t, client.writeRecord(append([]byte{1, 0, 2, 0, 3, 0, 0, 0, 16, 1, 0, 0x80}, challenge...)))
	hello, err := client.readRecord()
	require.NoError(t, err, "ServerHello")
	require.Len(t, hello, 30+len(cert), "ServerHello: %x", hello)
	require.Equal(t, cert, hello[11:11+len(cert)], "ServerHello: %x", hello)
	connID := hello[len(hello)-16:]
	master := []byte("0123456789abcdef")
	encrypted, err := rsa.EncryptPKCS1v15(rand.Reader, &key.PublicKey, master)
	require.NoError(t, err)
	masterKey := binary.BigEndian.AppendUint16([]byte{2, 1, 0, 0x80, 0, 0}, uint16(len(encrypted)))
	masterKey = append(masterKey, 0, 0)
	require.NoError(t, client.writeRecord(append(masterKey, encrypted...)))
	client.in.enable(master, '0', challenge, connID)
	client.out.enable(master, '1', challenge, connID)
	verify, err := client.readRecord()
	require.NoError(t, err, "ServerVerify")
	require.Equal(t, append([]byte{5}, challenge...), verify, "ServerVerify")
	require.NoError(t, client.writeRecord(append([]byte{3}, connID...)))
	finished, err := client.readRecord()
	require.NoError(t, err, "ServerFinished")
	require.Len(t, finished, 17, "ServerFinished: %x", finished)
	require.Equal(t, byte(6), finished[0], "ServerFinished: %x", finished)
	_, err = client.Write(want)
	require.NoError(t, err)
	got := make([]byte, len(want))
	_, err = io.ReadFull(client, got)
	require.NoError(t, err, "Aries stream did not round-trip")
	require.True(t, bytes.Equal(got, want), "Aries stream did not round-trip")
	require.NoError(t, <-serverDone)
}
