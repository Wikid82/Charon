package selfhop

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestContainsReservedText(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want bool
	}{
		{name: "empty string", in: "", want: false},
		{name: "exact upper case", in: SnapshotPlaceholder, want: true},
		{name: "lower case", in: "charon_self_hop_secret_redacted", want: true},
		{name: "mixed case", in: "Charon_Self_Hop_Secret_Redacted", want: true},
		{name: "substring with prefix and suffix", in: "a-" + SnapshotPlaceholder + ":8080", want: true},
		{name: "unicode long s folds to ascii S", in: "CHARON_ſELF_HOP_SECRET_REDACTED", want: true},
		{name: "missing final word", in: "CHARON_SELF_HOP_SECRET", want: false},
		{name: "extra underscore", in: "CHARON_SELF_HOP__SECRET_REDACTED", want: false},
		{name: "hyphen instead of underscore", in: "CHARON-SELF-HOP-SECRET-REDACTED", want: false},
		{name: "similar prefix only", in: "CHARON_SELF_HOP", want: false},
		{name: "unrelated host", in: "app.internal:3000", want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ContainsReservedText(tc.in))
		})
	}
}
