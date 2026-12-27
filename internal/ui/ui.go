// Package ui contains small terminal helpers shared by the update engine and
// provider packages.
package ui

import (
	"context"
	"fmt"
	"io"
	"strings"
)

// Confirm asks a yes/no question on w, reading the answer from r. The default
// answer (empty line) is yes. If r ends before an answer is given, Confirm
// returns false.
func Confirm(w io.Writer, r io.Reader) bool {
	for {
		fmt.Fprint(w, "\nProceed with update? [Y/n] ")

		line, err := readLine(r)
		if err != nil && line == "" {
			fmt.Fprintln(w)
			return false
		}

		switch strings.ToLower(strings.TrimSpace(line)) {
		case "", "y", "yes", "д", "да":
			return true
		case "n", "no", "н", "нет":
			return false
		default:
			fmt.Fprintln(w, "Please answer yes or no.")
			if err != nil {
				return false
			}
		}
	}
}

// ConfirmContext is like Confirm, but also returns the context error if ctx is
// canceled while waiting for an answer. This lets the update abort promptly on
// SIGINT/SIGTERM instead of blocking on stdin until the process is killed.
func ConfirmContext(ctx context.Context, w io.Writer, r io.Reader) (bool, error) {
	if ctx == nil {
		return Confirm(w, r), nil
	}
	result := make(chan bool, 1)
	go func() {
		result <- Confirm(w, r)
	}()
	select {
	case ok := <-result:
		return ok, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

// readLine reads one line without buffering ahead, so that any data left on
// stdin (for example a sudo password prompt) remains available to a child.
func readLine(r io.Reader) (string, error) {
	var line []byte
	buf := make([]byte, 1)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			if buf[0] == '\n' {
				return string(line), nil
			}
			if buf[0] != '\r' {
				line = append(line, buf[0])
			}
			continue
		}
		if err != nil {
			return string(line), err
		}
	}
}

// FormatSize formats a byte count in binary units.
func FormatSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for n/div >= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.2f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
