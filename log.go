package main

import (
	"fmt"
	"io"
	"os"
	"sync"
	"time"
)

var (
	logOut io.Writer = os.Stdout
	logMu  sync.Mutex
)

func logf(format string, a ...any) {
	logMu.Lock()
	defer logMu.Unlock()
	fmt.Fprintf(logOut, time.Now().Format("2006-01-02 15:04:05 ")+format+"\n", a...)
}
