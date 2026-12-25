package server

import (
	"os"
	"strings"
	"sync"
)

// LogBuffer keeps recent log lines for the interfaces and writes them to a
// file that is rotated once at maxLogFile.
type LogBuffer struct {
	mu    sync.Mutex
	lines []string
	path  string
	f     *os.File
	size  int64
}

const (
	maxLogLines = 2000
	maxLogFile  = 5 << 20
)

func NewLogBuffer(path string) (*LogBuffer, error) {
	l := &LogBuffer{path: path}
	if path == "" {
		return l, nil
	}
	return l, l.open()
}

func (l *LogBuffer) open() (err error) {
	if l.f, err = os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err != nil {
		return err
	}
	if st, err := l.f.Stat(); err == nil {
		l.size = st.Size()
	}
	return nil
}

func (l *LogBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	os.Stderr.Write(p)
	for _, line := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		l.lines = append(l.lines, line)
	}
	if n := len(l.lines) - maxLogLines; n > 0 {
		l.lines = append([]string(nil), l.lines[n:]...)
	}
	if l.f != nil {
		if l.size > maxLogFile {
			l.f.Close()
			l.f = nil
			os.Rename(l.path, l.path+".1")
			if l.open() != nil {
				return len(p), nil
			}
		}
		n, _ := l.f.Write(p)
		l.size += int64(n)
	}
	return len(p), nil
}

func (l *LogBuffer) Tail(n int) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string{}, l.lines[max(0, len(l.lines)-n):]...)
}
