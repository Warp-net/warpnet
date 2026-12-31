//nolint:all
package security

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIsEasyToGuess(t *testing.T) {
	for _, password := range []string{
		"Old1234$", "Password1!", "P@ssw0rd2026!", "Welcome2026!", "Qwerty123!", "Summer2025$", "Dragon!123",
		"Zxcvbnm1!", "1qaz2wsx!Q", "Aaaaaaaa1!", "Abcdefg1!", "Vadim1990!", "Privet123!", "Ghbdtn123!", "Gfhjkm2026!",
		"Alice1234$", "Ilovey0u!!1", "CorrectHorse1!", "$$$$$$$$Aa1", "4321Trewq!",
	} {
		require.True(t, IsPasswordEasyToGuess("alice", password), password)
	}
	for _, password := range []string{
		"Olive-Tunnel-83-Fabric", "aB3$xk9Q", "7hK!pw2Zr", "Tq9#mVx2Lb", "Лампа-Река-Мост-9aA", "Demo1!3f9a1c0b7e2d4",
	} {
		require.False(t, IsPasswordEasyToGuess("alice", password), password)
	}
	require.True(t, IsPasswordEasyToGuess("Xk9Qvw7Tz", "Xk9Qvw7Tz1!"), "the login adds nothing")
	require.True(t, IsPasswordEasyToGuess("", ""))
	require.NotPanics(t, func() { IsPasswordEasyToGuess("\xff\xfe", "\xff\xfe\xd0a1$") })
}
