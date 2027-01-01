//go:build !windows

package main

import "errors"

var errWindows = errors.New("this tool runs on Windows only")

func protect([]byte) ([]byte, error)   { return nil, errWindows }
func unprotect([]byte) ([]byte, error) { return nil, errWindows }
