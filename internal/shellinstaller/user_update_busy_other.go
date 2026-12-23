//go:build !windows && !linux && !darwin

package shellinstaller

func UserUpdatePreflight(string) (bool, error) { return false, nil }
