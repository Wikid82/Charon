package security

import "testing"

func TestValidateIconLink_AcceptsPublicHTTPSLiteral(t *testing.T) {
	got, err := ValidateIconLink("https://93.184.216.34/icon.png")
	if err != nil {
		t.Fatalf("ValidateIconLink returned error for a public https literal: %v", err)
	}
	if got != "https://93.184.216.34/icon.png" {
		t.Fatalf("ValidateIconLink normalized URL = %q, want the input unchanged", got)
	}
}

func TestValidateIconLink_RejectsUnsafeTargets(t *testing.T) {
	tests := map[string]string{
		"empty":            "",
		"plain http":       "http://93.184.216.34/icon.png",
		"ftp scheme":       "ftp://93.184.216.34/icon.png",
		"loopback literal": "https://127.0.0.1/icon.png",
		"private literal":  "https://10.0.0.5/icon.png",
		"link-local":       "https://169.254.169.254/latest/meta-data",
		"embedded user":    "https://user@93.184.216.34/icon.png",
	}
	for name, rawURL := range tests {
		t.Run(name, func(t *testing.T) {
			if got, err := ValidateIconLink(rawURL); err == nil {
				t.Fatalf("ValidateIconLink(%q) = %q, want an error", rawURL, got)
			}
		})
	}
}
