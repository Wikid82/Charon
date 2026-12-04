package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNormalizeForwardName(t *testing.T) {
	cases := map[string]string{
		"":             "",
		" ":            "",
		"[ ]":          "",
		"[]":           "",
		"[ :: ]":       "::",
		"[::1]":        "::1",
		"Example.COM.": "example.com",
		"[Host.]":      "host",
		"10.0.0.5":     "10.0.0.5",
	}
	for raw, want := range cases {
		assert.Equal(t, want, normalizeForwardName(raw), "input %q", raw)
	}
}

func TestForwardTargetName(t *testing.T) {
	cases := map[string]string{
		"":                       "",
		"http://":                "",
		"https://[ ]":            "",
		"http://Example.com:80/": "example.com",
		"[::1]:8080":             "::1",
		"  backend.local:9000  ": "backend.local",
		"[ ]:9000":               "",
	}
	for raw, want := range cases {
		assert.Equal(t, want, forwardTargetName(raw), "input %q", raw)
	}
}
