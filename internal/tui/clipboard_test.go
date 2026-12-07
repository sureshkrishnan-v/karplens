package tui

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
)

func TestWriteOSC52(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		text string
	}{
		{"node_why", "karplens why ip-10-0-1-101.ec2.internal"},
		{"pod_describe", "kubectl describe pod api-worker-7d9f -n prod"},
		{"nodepool_describe", "kubectl describe nodepool default"},
		{"nodeclaim_describe", "kubectl describe nodeclaim default-102"},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			if err := writeOSC52(&buf, tc.text); err != nil {
				t.Fatalf("writeOSC52(%q) error: %v", tc.text, err)
			}
			got := buf.String()
			want := "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(tc.text)) + "\x07"
			if got != want {
				t.Fatalf("writeOSC52(%q) = %q, want %q", tc.text, got, want)
			}
			// Decode payload back to verify round-trip integrity.
			payload := strings.TrimSuffix(strings.TrimPrefix(got, "\x1b]52;c;"), "\x07")
			decoded, err := base64.StdEncoding.DecodeString(payload)
			if err != nil {
				t.Fatalf("invalid base64 payload %q: %v", payload, err)
			}
			if string(decoded) != tc.text {
				t.Fatalf("decoded payload = %q, want %q", string(decoded), tc.text)
			}
		})
	}

	t.Run("nil_writer_returns_error", func(t *testing.T) {
		t.Parallel()
		if err := writeOSC52(nil, "karplens doctor"); err == nil {
			t.Fatalf("expected error for nil writer")
		}
	})
}
