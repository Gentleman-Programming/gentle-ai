package reviewtransaction

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// #6321: the clone-local off switch must be recordable in a clone on an SMB
// share. Only a refusal that names a remote volume is tolerated, and only for
// a real directory; every other refusal keeps failing closed.
func TestValidateRARSwitchParentAcceptsOnlyRemoteRefusalsOfARealDirectory(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing")

	remote := func(spelling string) error {
		return &UnsupportedAuthorityFilesystemError{Path: spelling, Remote: true}
	}
	tests := []struct {
		name    string
		path    string
		refusal error
		wantErr bool
	}{
		{"UNC", dir, remote(`\\server\share\repo\.git`), false},
		{"mapped drive", dir, remote(`Y:\repo\.git`), false},
		{`\\?\UNC\ spelling`, dir, remote(`\\?\UNC\server\share\repo\.git`), false},
		{"no refusal", dir, nil, false},
		{"remote refusal on a file", file, remote(`\\server\share\repo\.git`), true},
		{"remote refusal on a missing path", missing, remote(`\\server\share\repo\.git`), true},
		{"unsupported local filesystem", dir, &UnsupportedAuthorityFilesystemError{Path: `E:\repo\.git`, Filesystem: "exFAT"}, true},
		{"unproven local volume", dir, &UnsupportedAuthorityFilesystemError{Path: `\\?\C:\repo\.git`, Reason: "the volume is not probed"}, true},
		{"unrelated refusal", dir, errUnsafeRARAuthorityPath, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateRARSwitchParentWith(tt.path, func(string) error { return tt.refusal })
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateRARSwitchParentWith() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr && tt.refusal != nil && !errors.Is(err, errUnsafeRARAuthorityPath) && !errors.Is(err, tt.refusal) && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("refusal lost its cause: %v", err)
			}
		})
	}
}
