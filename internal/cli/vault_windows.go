//go:build windows

package cli

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// protected is a file that Windows encrypts for the signed-in user.
type protected struct{ file fileVault }

func systemVault(dir string) vault { return protected{fileVault(filepath.Join(dir, "protected.json"))} }

func blob(b []byte) *windows.DataBlob {
	if len(b) == 0 {
		return &windows.DataBlob{}
	}
	return &windows.DataBlob{Size: uint32(len(b)), Data: &b[0]}
}

func take(b windows.DataBlob) []byte {
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(b.Data)))
	return append([]byte{}, unsafe.Slice(b.Data, b.Size)...)
}

func (p protected) get(url string) (string, error) {
	raw, err := p.file.get(url)
	if err != nil {
		return "", err
	}
	b, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return "", err
	}
	var out windows.DataBlob
	if err := windows.CryptUnprotectData(blob(b), nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return "", err
	}
	return string(take(out)), nil
}

func (p protected) set(url, secret string) error {
	var out windows.DataBlob
	if err := windows.CryptProtectData(blob([]byte(secret)), nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return err
	}
	return p.file.set(url, base64.StdEncoding.EncodeToString(take(out)))
}

func (p protected) remove(url string) error { return p.file.remove(url) }

func lockFile(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &windows.Overlapped{})
}
