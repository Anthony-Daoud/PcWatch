package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// The key is encrypted with DPAPI, so a copied file is useless on another PC or account.
func dpapi(in []byte, f func(in, out *windows.DataBlob) error) ([]byte, error) {
	var out windows.DataBlob
	if err := f(&windows.DataBlob{Size: uint32(len(in)), Data: &in[0]}, &out); err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...), nil
}

func protect(b []byte) ([]byte, error) {
	return dpapi(b, func(in, out *windows.DataBlob) error { return windows.CryptProtectData(in, nil, nil, 0, nil, 0, out) })
}

func unprotect(b []byte) ([]byte, error) {
	return dpapi(b, func(in, out *windows.DataBlob) error { return windows.CryptUnprotectData(in, nil, nil, 0, nil, 0, out) })
}
