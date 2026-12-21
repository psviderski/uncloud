package main

import (
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
)

func TestFormatLocalAddress(t *testing.T) {
	t.Parallel()

	const addr = "127.0.0.1:34941"

	tests := []struct {
		name       string
		remotePort int
		wantURL    string
	}{
		{
			name:       "common HTTP port links to HTTP",
			remotePort: 8080,
			wantURL:    "http://127.0.0.1:34941",
		},
		{
			name:       "unknown port links to HTTP",
			remotePort: 9001,
			wantURL:    "http://127.0.0.1:34941",
		},
		{
			name:       "TLS port links to HTTPS",
			remotePort: 8443,
			wantURL:    "https://127.0.0.1:34941",
		},
		{
			name:       "database port links to its scheme",
			remotePort: 5432,
			wantURL:    "postgres://127.0.0.1:34941",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := formatLocalAddress(addr, tt.remotePort)
			assert.Equal(t, ansi.SetHyperlink(tt.wantURL)+addr+ansi.ResetHyperlink(), got)
		})
	}
}
