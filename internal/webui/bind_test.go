package webui

import "testing"

func TestValidatePrivateListenAddr_Valid(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "tailscale ipv4",
			in:   "100.82.105.34:8090",
			want: "100.82.105.34:8090",
		},
		{
			name: "tailscale ipv4 cgnat start",
			in:   "100.64.0.1:8080",
			want: "100.64.0.1:8080",
		},
		{
			name: "loopback ipv4",
			in:   "127.0.0.1:8090",
			want: "127.0.0.1:8090",
		},
		{
			name: "localhost normalized",
			in:   "localhost:8090",
			want: "127.0.0.1:8090",
		},
		{
			name: "tailscale ipv6 ula",
			in:   "[fd7a:115c:a1e0::c701:69d7]:8090",
			want: "[fd7a:115c:a1e0::c701:69d7]:8090",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ValidatePrivateListenAddr(tc.in)
			if err != nil {
				t.Fatalf("ValidatePrivateListenAddr(%q) unexpected error: %v", tc.in, err)
			}
			if got != tc.want {
				t.Fatalf("ValidatePrivateListenAddr(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestValidatePrivateListenAddr_Invalid(t *testing.T) {
	invalidAddrs := []string{
		"",
		":8090",
		"0.0.0.0:8090",
		"[::]:8090",
		"187.41.126.101:8090",
		"8.8.8.8:8090",
		"example.com:8090",
	}

	for _, addr := range invalidAddrs {
		t.Run(addr, func(t *testing.T) {
			if got, err := ValidatePrivateListenAddr(addr); err == nil {
				t.Fatalf("ValidatePrivateListenAddr(%q) = %q, want error", addr, got)
			}
		})
	}
}

func TestIsAllowedPrivateIP_Nil(t *testing.T) {
	if IsAllowedPrivateIP(nil) {
		t.Fatal("IsAllowedPrivateIP(nil) = true, want false")
	}
}
