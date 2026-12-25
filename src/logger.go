package main

import (
	"fmt"
	"io"
	"os"
	"sync"
)

// CondLogger is a goroutine-safe logger that writes to stdout. Router
// diagnostics stay on stdout; the model logs are relayed from the switch
// (/trunk/v1/logs proxies its /admin/logs). The router keeps no model log
// ring; the only in-memory buffer is the exec output ring (supervise.go).
type CondLogger struct {
	out io.Writer
	mu  sync.Mutex
}

func NewLogger() *CondLogger {
	return &CondLogger{out: os.Stdout}
}

func (l *CondLogger) Printf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprintf(l.out, format+"\n", args...)
}
