package ui

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestConfirm(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  bool
	}{
		{"yes", "y\n", true},
		{"yes upper", "Y\n", true},
		{"empty defaults to yes", "\n", true},
		{"yes word", "yes\n", true},
		{"russian yes", "да\n", true},
		{"no", "n\n", false},
		{"no word", "no\n", false},
		{"russian no", "нет\n", false},
		{"eof", "", false},
		{"y without newline", "y", true},
		{"n without newline", "n", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			if got := Confirm(&out, strings.NewReader(tt.input)); got != tt.want {
				t.Fatalf("Confirm(%q) = %v, want %v", tt.input, got, tt.want)
			}
		})
	}
}

func TestConfirmReprompts(t *testing.T) {
	var out bytes.Buffer
	if got := Confirm(&out, strings.NewReader("maybe\ny\n")); !got {
		t.Fatal("Confirm() = false, want true after re-prompt")
	}
	if !strings.Contains(out.String(), "Please answer yes or no.") {
		t.Fatalf("stdout = %q", out.String())
	}
}

func TestConfirmContextCanceled(t *testing.T) {
	pr, pw := io.Pipe()
	defer pr.Close()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()

	ok, err := ConfirmContext(ctx, io.Discard, pr)
	if ok || !errors.Is(err, context.Canceled) {
		t.Fatalf("ConfirmContext() = %v, %v; want false, context.Canceled", ok, err)
	}
	_ = pw.Close()
}

func TestReadLineDoesNotOverRead(t *testing.T) {
	r := strings.NewReader("y\nsecret\n")
	line, err := readLine(r)
	if err != nil || line != "y" {
		t.Fatalf("readLine() = %q, %v; want \"y\", nil", line, err)
	}
	rest, _ := io.ReadAll(r)
	if string(rest) != "secret\n" {
		t.Fatalf("readLine consumed too much input: %q", string(rest))
	}
}

func TestFormatSize(t *testing.T) {
	tests := []struct {
		in   int64
		want string
	}{
		{0, "0 B"},
		{1023, "1023 B"},
		{1024, "1.00 KiB"},
		{1 << 20, "1.00 MiB"},
		{3 << 30, "3.00 GiB"},
	}
	for _, tt := range tests {
		if got := FormatSize(tt.in); got != tt.want {
			t.Errorf("FormatSize(%d) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
