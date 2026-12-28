package password_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/dead-game-entrepreneurs/rei-nation/internal/service/password"
)

func TestVerify(t *testing.T) {
	legacy := "tsfp-pbkdf2-sha256$200000$ABEiM0RVZneImaq7zN3u/w$zIxkCkk8EKxKh6AIEb2p1UqdDFhzgSdke893n+kliMU"
	require.True(t, password.Verify(legacy, "game-pass"), "legacy PBKDF2 password verification failed")
	require.False(t, password.Verify(legacy, "wrong"), "legacy PBKDF2 password verification failed")
	hash, err := bcrypt.GenerateFromPassword([]byte("new-pass"), bcrypt.MinCost)
	require.NoError(t, err)
	require.True(t, password.Verify(string(hash), "new-pass"), "bcrypt password verification failed")
	require.False(t, password.Verify(string(hash), "wrong"), "bcrypt password verification failed")
	password72 := strings.Repeat("x", 72)
	hash, err = bcrypt.GenerateFromPassword([]byte(password72), bcrypt.MinCost)
	require.NoError(t, err)
	require.True(t, password.Verify(string(hash), password72), "bcrypt password length boundary was not enforced")
	require.False(t, password.Verify(string(hash), password72+"x"), "bcrypt password length boundary was not enforced")
	for _, malformed := range []string{"tsfp-pbkdf2-sha256$", "tsfp-pbkdf2-sha256$0$AA$AA", "not-a-hash"} {
		require.False(t, password.Verify(malformed, "anything"), "accepted malformed hash %q", malformed)
	}
}
