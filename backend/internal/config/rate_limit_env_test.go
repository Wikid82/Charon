package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestGetEnvPositiveIntAny(t *testing.T) {
	cases := []struct {
		name  string
		value string
		want  int
	}{
		{"unset", "", 0},
		{"valid", "42", 42},
		{"not a number", "abc", 0},
		{"zero", "0", 0},
		{"negative", "-4", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TEST_POSITIVE_INT", tc.value)
			assert.Equal(t, tc.want, getEnvPositiveIntAny("TEST_POSITIVE_INT"))
		})
	}
}
