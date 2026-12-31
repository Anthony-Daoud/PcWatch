//go:build release

package main

import _ "embed"

// serviceExe is the service, built just before this window. See build.sh.
//
//go:embed pcwatch.bin
var serviceExe []byte
