package main

import (
	"bytes"
	"errors"
	"testing"
)

type failedReportWriter struct {
	remaining int
}

func (w *failedReportWriter) Write(p []byte) (int, error) {
	if w.remaining == 0 {
		return 0, errors.New("private output failure details")
	}
	w.remaining--
	return len(p), nil
}

func TestReportWriteFailure(t *testing.T) {
	for _, tc := range []struct {
		name      string
		violation bool
		remaining int
	}{
		{"clean summary", false, 0},
		{"first diagnostic", true, 0},
		{"later diagnostic", true, 1},
		{"summary after diagnostics", true, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := repository(t)
			if tc.violation {
				write(t, root, "internal/paths/a.go", source("paths", modulePath+"/internal/config", "_", false))
				write(t, root, "internal/paths/b.go", source("paths", modulePath+"/internal/git", "_", false))
			}
			var stderr bytes.Buffer
			if got := run([]string{"-root", root}, &failedReportWriter{remaining: tc.remaining}, &stderr); got != 2 {
				t.Fatalf("exit %d, want operational failure 2", got)
			}
			if got := stderr.String(); got != "importcheck: cannot write report\n" {
				t.Fatalf("unexpected stderr: %q", got)
			}
		})
	}
}

func TestReportAndErrorOutputFailure(t *testing.T) {
	if got := run([]string{"-root", repository(t)}, &failedReportWriter{}, &failedReportWriter{}); got != 2 {
		t.Fatalf("exit %d when both streams failed, want 2", got)
	}
}
