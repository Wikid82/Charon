package caddy

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/security/selfhop"
)

// hopSnapshotDoc builds a snapshot document with one reverse_proxy handler whose
// hop secret header holds headerValues and whose dial is dial. The extra map is
// merged into the top level of the document.
func hopSnapshotDoc(t *testing.T, dial string, headerValues []any, extra map[string]any) []byte {
	t.Helper()
	doc := map[string]any{
		"apps": map[string]any{
			"http": map[string]any{
				"servers": map[string]any{
					"srv0": map[string]any{
						"routes": []any{
							map[string]any{
								"handle": []any{
									map[string]any{
										"handler":   "reverse_proxy",
										"upstreams": []any{map[string]any{"dial": dial}},
										"headers": map[string]any{
											"request": map[string]any{
												"set": map[string]any{
													selfhop.HeaderSecret: headerValues,
												},
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}
	for k, v := range extra {
		doc[k] = v
	}
	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	return raw
}

func placeholderSlot() []any { return []any{selfhop.SnapshotPlaceholder} }

func TestRestoreHopSecret_Cases(t *testing.T) {
	secret := testHopSecret(t)
	m := &Manager{hopSecret: secret, hopPort: "8080"}
	live := secret.Reveal()

	tests := []struct {
		name       string
		doc        []byte
		wantErr    bool
		wantSecret bool
	}{
		{
			name:       "header slot is filled",
			doc:        hopSnapshotDoc(t, "127.0.0.1:8080", placeholderSlot(), nil),
			wantSecret: true,
		},
		{
			name:    "placeholder in dial",
			doc:     hopSnapshotDoc(t, selfhop.SnapshotPlaceholder+":8080", placeholderSlot(), nil),
			wantErr: true,
		},
		{
			name:    "placeholder as substring of dial",
			doc:     hopSnapshotDoc(t, "x"+selfhop.SnapshotPlaceholder+"y:8080", placeholderSlot(), nil),
			wantErr: true,
		},
		{
			name:    "lowercased placeholder in dial",
			doc:     hopSnapshotDoc(t, "charon_self_hop_secret_redacted:8080", []any{"ok"}, nil),
			wantErr: true,
		},
		{
			name:    "placeholder as object key",
			doc:     hopSnapshotDoc(t, "127.0.0.1:8080", []any{"ok"}, map[string]any{selfhop.SnapshotPlaceholder: 1}),
			wantErr: true,
		},
		{
			name:    "placeholder in a top level field",
			doc:     hopSnapshotDoc(t, "127.0.0.1:8080", []any{"ok"}, map[string]any{"note": "a " + selfhop.SnapshotPlaceholder}),
			wantErr: true,
		},
		{
			name:    "placeholder as substring of header value",
			doc:     hopSnapshotDoc(t, "127.0.0.1:8080", []any{"Bearer " + selfhop.SnapshotPlaceholder}, nil),
			wantErr: true,
		},
		{
			name:    "lowercased header slot is not filled",
			doc:     hopSnapshotDoc(t, "127.0.0.1:8080", []any{"charon_self_hop_secret_redacted"}, nil),
			wantErr: true,
		},
		{
			name: "document without placeholder is loaded as written",
			doc:  hopSnapshotDoc(t, "127.0.0.1:8080", []any{"ok"}, nil),
		},
		{
			name:    "slot under a proxy to a foreign address",
			doc:     hopSnapshotDoc(t, "203.0.113.5:80", placeholderSlot(), nil),
			wantErr: true,
		},
		{
			name:    "placeholder in a non proxy handler",
			doc:     []byte(`{"handler":"static_response","headers":{"request":{"set":{"` + selfhop.HeaderSecret + `":["` + selfhop.SnapshotPlaceholder + `"]}}}}`),
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, err := m.restoreHopSecret(tc.doc)
			if tc.wantErr {
				require.ErrorIs(t, err, errSnapshotPlaceholderMisplaced)
				assert.Nil(t, out)
				return
			}
			require.NoError(t, err)
			if tc.wantSecret {
				assert.Contains(t, string(out), live)
				assert.NotContains(t, string(out), selfhop.SnapshotPlaceholder)
				return
			}
			assert.Equal(t, tc.doc, out)
		})
	}
}

func TestRestoreHopSecret_NoPlaceholderIsUnchanged(t *testing.T) {
	m := &Manager{}
	doc := []byte(`{"apps":{"http":{}}}`)
	out, err := m.restoreHopSecret(doc)
	require.NoError(t, err)
	assert.Equal(t, doc, out)
}

func TestRestoreHopSecret_SlotWithoutLiveSecretIsRefused(t *testing.T) {
	m := &Manager{}
	out, err := m.restoreHopSecret(hopSnapshotDoc(t, "127.0.0.1:8080", placeholderSlot(), nil))
	require.ErrorIs(t, err, errSnapshotNoLiveHopValue)
	assert.Nil(t, out)
}

func TestRestoreHopSecret_InvalidJSON(t *testing.T) {
	m := &Manager{hopSecret: testHopSecret(t)}
	_, err := m.restoreHopSecret([]byte("{"))
	require.Error(t, err)
}

func TestRedactRestore_RoundTrip(t *testing.T) {
	secret := testHopSecret(t)
	m := &Manager{hopSecret: secret, hopPort: "8080"}
	doc := hopSnapshotDoc(t, "127.0.0.1:8080", []any{secret.Reveal()}, nil)

	redacted := m.redactHopSecret(doc)
	assert.NotContains(t, string(redacted), secret.Reveal())
	assert.Contains(t, string(redacted), selfhop.SnapshotPlaceholder)

	restored, err := m.restoreHopSecret(redacted)
	require.NoError(t, err)
	assert.JSONEq(t, string(doc), string(restored))
}

// writeSnapshotFile stores raw as the only snapshot in dir.
func writeSnapshotFile(t *testing.T, dir string, raw []byte) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config-1.json"), raw, 0o600))
}

func TestManager_Rollback_HopSnapshotRestoration(t *testing.T) {
	tests := []struct {
		name     string
		doc      func(t *testing.T) []byte
		wantLoad bool
	}{
		{
			name: "structural header slot restores and loads",
			doc: func(t *testing.T) []byte {
				return hopSnapshotDoc(t, "127.0.0.1:8080", placeholderSlot(), nil)
			},
			wantLoad: true,
		},
		{
			name: "placeholder in a dial is refused and nothing loads",
			doc: func(t *testing.T) []byte {
				return hopSnapshotDoc(t, "h"+selfhop.SnapshotPlaceholder+":8080", placeholderSlot(), nil)
			},
		},
		{
			name: "placeholder in a domain field is refused and nothing loads",
			doc: func(t *testing.T) []byte {
				return hopSnapshotDoc(t, "127.0.0.1:8080", placeholderSlot(), map[string]any{"domains": []any{"x.example.com" + selfhop.SnapshotPlaceholder}})
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m, client, _, dir := newHopManager(t)
			secret := testHopSecret(t)
			m.SetSelfHop(secret, "8080", testHopInstance)
			writeSnapshotFile(t, dir, tc.doc(t))

			err := m.rollback(context.Background())
			if !tc.wantLoad {
				require.ErrorIs(t, err, errSnapshotPlaceholderMisplaced)
				assert.Empty(t, client.loaded)
				return
			}
			require.NoError(t, err)
			require.Len(t, client.loaded, 1)
			raw, marshalErr := json.Marshal(client.loaded[0])
			require.NoError(t, marshalErr)
			assert.Contains(t, string(raw), secret.Reveal())
			assert.NotContains(t, string(raw), selfhop.SnapshotPlaceholder)
		})
	}
}

func TestManager_ApplyConfig_StoredRowWithReservedTextStillGenerates(t *testing.T) {
	m, client, db, _ := newHopManager(t)
	m.SetSelfHop(testHopSecret(t), "8080", testHopInstance)
	require.NoError(t, db.Create(&models.ProxyHost{
		UUID: "u-stored", DomainNames: "stored.example.com",
		ForwardHost: selfhop.SnapshotPlaceholder, ForwardPort: 3000, Enabled: true,
	}).Error)

	require.NoError(t, m.ApplyConfig(context.Background()))
	require.Len(t, client.loaded, 1)

	// The snapshot carries reserved text outside the hop header, so rollback refuses it.
	err := m.rollback(context.Background())
	require.ErrorIs(t, err, errSnapshotPlaceholderMisplaced)
	assert.Len(t, client.loaded, 1)
}

func TestRestoreHopSecret_MixedUpstreamsAreRefused(t *testing.T) {
	m := &Manager{hopSecret: testHopSecret(t), hopPort: "8080"}
	doc := []byte(`{"handler":"reverse_proxy","upstreams":[{"dial":"127.0.0.1:8080"},{"dial":"203.0.113.5:80"}],` +
		`"headers":{"request":{"set":{"` + selfhop.HeaderSecret + `":["` + selfhop.SnapshotPlaceholder + `"]}}}}`)
	out, err := m.restoreHopSecret(doc)
	require.ErrorIs(t, err, errSnapshotPlaceholderMisplaced)
	assert.Nil(t, out)
}

func TestRestoreHopSecret_ForeignUpstreamRollbackLoadsNothing(t *testing.T) {
	m, client, _, dir := newHopManager(t)
	m.SetSelfHop(testHopSecret(t), "8080", testHopInstance)
	writeSnapshotFile(t, dir, hopSnapshotDoc(t, "203.0.113.5:80", placeholderSlot(), nil))

	err := m.rollback(context.Background())
	require.ErrorIs(t, err, errSnapshotPlaceholderMisplaced)
	assert.Empty(t, client.loaded)
}

func TestRestoreHopSecret_NumbersRoundTripLiterally(t *testing.T) {
	m := &Manager{hopSecret: testHopSecret(t), hopPort: "8080"}
	doc := []byte(`{"big":9007199254740993,"exp":1e21,"handler":"reverse_proxy","upstreams":[{"dial":"127.0.0.1:8080"}],"headers":{"request":{"set":{"` +
		selfhop.HeaderSecret + `":["` + selfhop.SnapshotPlaceholder + `"]}}}}`)
	out, err := m.restoreHopSecret(doc)
	require.NoError(t, err)
	assert.Contains(t, string(out), `"big":9007199254740993`)
	assert.Contains(t, string(out), `"exp":1e21`)
}

func TestRestoreHopSecret_ProxyWithoutUpstreamsIsRefused(t *testing.T) {
	m := &Manager{hopSecret: testHopSecret(t), hopPort: "8080"}
	doc := []byte(`{"handler":"reverse_proxy","headers":{"request":{"set":{"` +
		selfhop.HeaderSecret + `":["` + selfhop.SnapshotPlaceholder + `"]}}}}`)
	out, err := m.restoreHopSecret(doc)
	require.ErrorIs(t, err, errSnapshotPlaceholderMisplaced)
	assert.Nil(t, out)
}

func TestManager_Rollback_UnreadableSnapshotLoadsNothing(t *testing.T) {
	m, client, _, dir := newHopManager(t)
	m.SetSelfHop(testHopSecret(t), "8080", testHopInstance)
	writeSnapshotFile(t, dir, []byte("{"))

	err := m.rollback(context.Background())
	require.ErrorContains(t, err, "restore snapshot")
	assert.Empty(t, client.loaded)
}

func TestManager_Rollback_PlaceholderWithoutLiveValueLoadsNothing(t *testing.T) {
	m, client, _, dir := newHopManager(t)
	writeSnapshotFile(t, dir, hopSnapshotDoc(t, "127.0.0.1:8080", placeholderSlot(), nil))

	err := m.rollback(context.Background())
	require.ErrorIs(t, err, errSnapshotNoLiveHopValue)
	assert.Empty(t, client.loaded)
}

func TestRestoreHopSecret_TrailingDataIsRefused(t *testing.T) {
	m := &Manager{hopSecret: testHopSecret(t)}
	_, err := m.restoreHopSecret([]byte(`{"a":1} {"b":2}`))
	require.ErrorIs(t, err, errSnapshotTrailingData)
}

// decodeKeepingNumbers decodes a JSON document with numbers kept as their literal text, so two documents compare
// equal only when every value matches.
func decodeKeepingNumbers(t *testing.T, raw []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc any
	require.NoError(t, dec.Decode(&doc))
	return doc
}

// The sign-in gateway check is a reverse_proxy to Charon's own API that carries the hop secret, so a snapshot of a
// gateway config must redact the secret and restore it exactly.
func TestRedactRestore_ForwardAuthCheckRoundTrip(t *testing.T) {
	secret := testHopSecret(t)
	m := &Manager{hopSecret: secret, hopPort: "8080"}
	cfg := generateWithOpts(t, []models.ProxyHost{gatewayHost()}, WithSelfHop(context.Background(), SelfHopSettings{Secret: secret, Port: "8080"}), WithForwardAuth(true))
	live, err := json.Marshal(cfg)
	require.NoError(t, err)

	redacted := m.redactHopSecret(live)
	require.NotContains(t, string(redacted), secret.Reveal(), "the stored snapshot never holds the live secret")
	require.Contains(t, string(redacted), selfhop.SnapshotPlaceholder)
	require.True(t, containsReservedPlaceholder(decodeKeepingNumbers(t, redacted)), "the placeholder sits in the check's hop slot")

	restored, err := m.restoreHopSecret(redacted)
	require.NoError(t, err, "the placeholder in the check's hop slot is accepted")
	assert.Equal(t, decodeKeepingNumbers(t, live), decodeKeepingNumbers(t, restored))
}
