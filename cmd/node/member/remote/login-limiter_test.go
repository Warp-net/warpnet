//nolint:all
package remote

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestLoginLimiter_CountsFailuresPerSubnet(t *testing.T) {
	for name, tt := range map[string]struct{ failed, same, other string }{
		"IPv4":        {"203.0.113.7:1", "203.0.113.7:2", "203.0.113.8:1"},
		"mapped IPv4": {"203.0.113.7:1", "[::ffff:203.0.113.7]:2", "[::ffff:203.0.113.8]:2"},
		"IPv6":        {"[2001:db8:1:2:aaaa::1]:1", "[2001:db8:1:2:bbbb::9]:2", "[2001:db8:1:3::1]:1"},
		"no port":     {"2001:db8:1:2:aaaa::1", "[2001:db8:1:2:bbbb::9]:2", "2001:db8:1:3::1"},
		"no address":  {"pipe", "pipe", "another"},
	} {
		limiter := newLoginLimiter()
		for range loginFailuresLimit - 1 {
			limiter.addFailure(tt.failed)
		}
		assert.True(t, limiter.isAllowed(tt.same), name)
		limiter.addFailure(tt.failed)
		assert.False(t, limiter.isAllowed(tt.same), name)
		assert.True(t, limiter.isAllowed(tt.other), name)
	}
}
