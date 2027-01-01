//go:build race

package recovery

// isSlow: under the race detector a login takes many times longer.
const isSlow = true
