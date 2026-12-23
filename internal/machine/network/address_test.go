package network

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestParseIP2LocationIP(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		body    string
		want    netip.Addr
		wantErr bool
	}{
		{
			name: "ipv4 response",
			body: `{"ip":"8.8.8.8","country_code":"US","country_name":"United States of America"}`,
			want: netip.MustParseAddr("8.8.8.8"),
		},
		{
			name: "ipv6 response",
			body: `{"ip":"2001:4860:4860::8888","country_code":"US"}`,
			want: netip.MustParseAddr("2001:4860:4860::8888"),
		},
		{
			name:    "empty ip",
			body:    `{"ip":""}`,
			wantErr: true,
		},
		{
			name:    "invalid json",
			body:    "not-json",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseIP2LocationIP([]byte(tt.body))
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestQueryIP_IP2Location(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ip":"203.0.113.42","country_code":"US"}`))
	}))
	defer srv.Close()

	got, err := queryIP(srv.URL, parseIP2LocationIP)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := netip.MustParseAddr("203.0.113.42")
	if got != want {
		t.Fatalf("got %v, want %v", got, want)
	}
}
