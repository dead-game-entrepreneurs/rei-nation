package tsfp

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/games/tsfp/relaynode"
)

func TestRemoteRelayControlAndForwarding(t *testing.T) {
	certFile, keyFile := relayCertificate(t)
	directory := t.TempDir()
	tokenFile := filepath.Join(directory, "token")
	secret := "synthetic-relay-token"
	require.NoError(t, os.WriteFile(tokenFile, []byte(secret+"\n"), 0o600))
	relayIP := netip.MustParseAddr("127.0.0.22")
	tokensFile := filepath.Join(directory, "tokens.txt")
	digest := sha256.Sum256([]byte(secret))
	credentials := fmt.Sprintf("test sha256:%x %s\n", digest, relayIP)
	require.NoError(t, os.WriteFile(tokensFile, []byte(credentials), 0o600))
	hub, err := newRemoteRelayHub(relayIP, tokensFile, certFile, keyFile)
	require.NoError(t, err)
	hub.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 2)
	go func() { done <- hub.serve(ctx, listener) }()
	go func() {
		done <- relaynode.Run(ctx, relaynode.Config{Server: listener.Addr().String(), CAFile: certFile,
			TokenFile: tokenFile, Name: "test", PublicIP: relayIP, Bind: relayIP,
			FirstPort: 22000, LastPort: 22099, AllowPrivate: true,
			Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	}()
	t.Cleanup(func() {
		cancel()
		for range 2 {
			assert.NoError(t, <-done)
		}
	})
	require.Eventually(t, hub.available, 3*time.Second, 10*time.Millisecond, "relay did not connect")
	host, guest := testUDP(t, "127.0.0.2"), testUDP(t, "127.0.0.3")
	room := hub.room("synthetic")
	require.NoError(t, room.add(1, host.LocalAddr().(*net.UDPAddr).AddrPort()))
	require.NoError(t, room.add(2, guest.LocalAddr().(*net.UDPAddr).AddrPort()))
	_, err = host.WriteToUDPAddrPort([]byte("host mapping"), room.address(2))
	require.NoError(t, err)
	data, source := receiveUDP(t, guest)
	require.Equal(t, "host mapping", string(data), "guest datagram from %s", source)
	require.Equal(t, room.address(1), source, "guest datagram source")
	_, err = guest.WriteToUDPAddrPort([]byte("guest reply"), room.address(1))
	require.NoError(t, err)
	data, source = receiveUDP(t, host)
	require.Equal(t, "guest reply", string(data), "host datagram from %s", source)
	require.Equal(t, room.address(2), source, "host datagram source")
	_, err = host.WriteToUDPAddrPort([]byte("host reply"), room.address(2))
	require.NoError(t, err)
	data, source = receiveUDP(t, guest)
	require.Equal(t, "host reply", string(data), "guest datagram from %s", source)
	require.Equal(t, room.address(1), source, "guest datagram source")
	remote := room.(*remoteRelayRoom)
	_, err = hub.request(relayControlMessage{Op: "close", Room: remote.id}, time.Second)
	require.NoError(t, err, "simulate relay room loss")
	third := testUDP(t, "127.0.0.4")
	require.ErrorIs(t, room.add(3, third.LocalAddr().(*net.UDPAddr).AddrPort()), errRelayRoomLost,
		"add after relay room loss")
	room.close()
}

func TestRemoteRelayServeClosesUnauthenticatedConnections(t *testing.T) {
	certFile, keyFile := relayCertificate(t)
	directory := t.TempDir()
	tokensFile := filepath.Join(directory, "tokens.txt")
	relayIP := netip.MustParseAddr("127.0.0.22")
	digest := sha256.Sum256([]byte("synthetic-relay-token"))
	require.NoError(t, os.WriteFile(tokensFile, []byte(fmt.Sprintf("test sha256:%x %s\n", digest, relayIP)), 0o600))
	hub, err := newRemoteRelayHub(relayIP, tokensFile, certFile, keyFile)
	require.NoError(t, err)
	hub.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- hub.serve(ctx, listener) }()
	conn, err := net.Dial("tcp4", listener.Addr().String())
	require.NoError(t, err)
	defer conn.Close()
	_, err = conn.Write([]byte{0x16})
	require.NoError(t, err)
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(time.Second):
		require.FailNow(t, "relay hub did not wait for and close an unauthenticated handler")
	}
}

func relayCertificate(t *testing.T) (string, string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	now := time.Now()
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "relay-control"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	directory := t.TempDir()
	certFile, keyFile := filepath.Join(directory, "cert.pem"), filepath.Join(directory, "key.pem")
	require.NoError(t, os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600))
	require.NoError(t, os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0o600))
	return certFile, keyFile
}
