//go:build !windows

package fsbusy

// Transient is always false off Windows, so behavior there is unchanged.
func Transient(error) bool { return false }
