package caddy

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/security/selfhop"
)

const testLiveSecret = "live-secret-for-load-pass-tests-0000000000000000"

// testPass is the load pass of the proxy under test: API port 8080, instance "inst".
var testPass = loadPass{secret: testLiveSecret, port: "8080", marker: "inst"}

// decodeObject decodes one JSON object the way the load pass sees a configuration.
func decodeObject(t *testing.T, raw string) map[string]any {
	t.Helper()
	var obj map[string]any
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	dec.UseNumber()
	require.NoError(t, dec.Decode(&obj))
	return obj
}

// proxyObject builds a reverse_proxy handler with the given destinations and header set map.
func proxyObject(t *testing.T, dials []string, set string) map[string]any {
	t.Helper()
	ups := ""
	for i, d := range dials {
		if i > 0 {
			ups += ","
		}
		ups += `{"dial":"` + d + `"}`
	}
	return decodeObject(t, `{"handler":"reverse_proxy","upstreams":[`+ups+`],"headers":{"request":{"set":`+set+`}}}`)
}

func requestOpsOf(obj map[string]any) map[string]any {
	return obj["headers"].(map[string]any)["request"].(map[string]any)
}

func TestNormalizeFieldNames_FoldsKnownNames(t *testing.T) {
	doc := decodeObject(t, `{"apps":{"http":{"servers":{"s":{"Routes":[{"Handle":[{"Handler":"reverse_proxy","Upstreams":[{"Dial":"127.0.0.1:8080"}],"Headers":{"Request":{"Delete":["X-Old"]}}}]}]}}}}}`)
	require.NoError(t, NormalizeFieldNames(doc))

	handler := doc["apps"].(map[string]any)["http"].(map[string]any)["servers"].(map[string]any)["s"].(map[string]any)["routes"].([]any)[0].(map[string]any)["handle"].([]any)[0].(map[string]any)
	assert.Equal(t, "reverse_proxy", handler["handler"])
	assert.Equal(t, []any{"X-Old"}, requestOpsOf(handler)["delete"])
	assert.Equal(t, "127.0.0.1:8080", handler["upstreams"].([]any)[0].(map[string]any)["dial"])
}

func TestNormalizeFieldNames_LeavesHeaderNamesAndUnknownKeys(t *testing.T) {
	doc := decodeObject(t, `{"Set":{"Port":["1"],"DIAL":["2"]},"Vars":{"Foo":"x"},"Dial":"127.0.0.1:1"}`)
	// Folded keys: "Dial" -> "dial" and "Set" -> "set". Keys inside the header-op map are not folded.
	require.NoError(t, NormalizeFieldNames(doc))

	assert.Contains(t, doc, "dial")
	assert.Contains(t, doc, "set")
	assert.Equal(t, map[string]any{"Port": []any{"1"}, "DIAL": []any{"2"}}, doc["set"])
	assert.Equal(t, map[string]any{"Foo": "x"}, doc["Vars"], "unknown keys keep their case")
}

func TestNormalizeFieldNames_AmbiguousKeysAreRefused(t *testing.T) {
	doc := decodeObject(t, `{"handler":"reverse_proxy","Upstreams":[],"upstreams":[]}`)
	require.ErrorIs(t, NormalizeFieldNames(doc), ErrAmbiguousFieldName)

	nested := decodeObject(t, `{"apps":{"Handle":[],"handle":[]}}`)
	require.ErrorIs(t, NormalizeFieldNames(nested), ErrAmbiguousFieldName)

	folded := decodeObject(t, `{"headers":{},"headerſ":{}}`)
	require.ErrorIs(t, NormalizeFieldNames(folded), ErrAmbiguousFieldName, "a long s folds to s, so the two keys name one field")
}

// encoding/json and Caddy match field names with simple case folding, where U+017F (long s)
// folds to s and U+212A (Kelvin sign) folds to k. ToLower alone misses both.
func TestNormalizeFieldNames_SimpleFoldingRenamesKeys(t *testing.T) {
	doc := decodeObject(t, `{"headerſ":{"request":{"delete":["X-Old"]}},"upſtreams":[{"dial":"127.0.0.1:1"}],"tranſport":{"protocol":"http"},"ſet":{"X-A":["1"]},"health_checKs":{}}`)
	require.NoError(t, NormalizeFieldNames(doc))

	assert.NotContains(t, doc, "headerſ")
	assert.Equal(t, []any{"X-Old"}, doc["headers"].(map[string]any)["request"].(map[string]any)["delete"])
	assert.Contains(t, doc, "upstreams")
	assert.Contains(t, doc, "transport")
	assert.Equal(t, map[string]any{"X-A": []any{"1"}}, doc["set"], "the folded key is a header-op parent and its keys stay as they are")
	assert.Contains(t, doc, "health_checks")
}

func TestFoldCase(t *testing.T) {
	assert.Equal(t, "s", foldCase("ſ"))
	assert.Equal(t, "k", foldCase("K"))
	assert.Equal(t, "x-charon-relayed", foldCase("X-Charon-Relayed"))
	assert.True(t, caddyDeleteMatches(foldCase("*ſelf*"), foldCase("X-Self-Hop")), "a pattern written with a long s matches after folding")
}

func TestNormalizeFieldNames_ArraysAreWalked(t *testing.T) {
	doc := decodeObject(t, `{"list":[{"Handler":"x"},{"HANDLER":"y"}]}`)
	require.NoError(t, NormalizeFieldNames(doc))
	list := doc["list"].([]any)
	assert.Equal(t, "x", list[0].(map[string]any)["handler"])
	assert.Equal(t, "y", list[1].(map[string]any)["handler"])
}

func TestCaddyDeleteMatches(t *testing.T) {
	tests := []struct {
		pattern, field string
		want           bool
	}{
		{"*", "x-charon-relayed", true},
		{"**", "x-charon-relayed", true},
		{"***", "x-charon-relayed", false},
		{"x-charon-relayed", "x-charon-relayed", true},
		{"x-charon-*", "x-charon-relayed", true},
		{"*-relayed", "x-charon-relayed", true},
		{"*relay*", "x-charon-relayed", true},
		{"x-other", "x-charon-relayed", false},
		{"x-charon-r*", "x-charon-relayed", true},
		{"*other", "x-charon-relayed", false},
	}
	for _, tc := range tests {
		assert.Equal(t, tc.want, caddyDeleteMatches(tc.pattern, tc.field), "pattern %q", tc.pattern)
	}
}

func TestMarkRelayed_DeleteRows(t *testing.T) {
	obj := proxyObject(t, []string{"127.0.0.1:9999"}, `{}`)
	requestOpsOf(obj)["delete"] = []any{
		"*", "**", "***", "X-Charon-Relayed", "x-charon-relayed", "X-Charon-*", "*-relayed", "*relay*",
		"{http.request.header.n}", "X-Other",
	}
	dropped, proofRemoved := markRelayed(obj, testPass)

	assert.False(t, proofRemoved)
	assert.Equal(t, 6, dropped)
	assert.Equal(t, []any{"*", "*", "***", "X-Other", "X-Charon-Self-Hop", "X-Charon-Self-Hop-Client", "X-Charon-Self-Hop-Peer", "X-Charon-Self-Hop-Forwarded"}, requestOpsOf(obj)["delete"])
}

func TestMarkRelayed_SetAddReplaceRows(t *testing.T) {
	obj := proxyObject(t, []string{"127.0.0.1:9999"}, `{"x-charon-relayed":["bad"],"{http.vars.n}":["bad"],"X-Other":["keep"]}`)
	requestOpsOf(obj)["add"] = map[string]any{"x-charon-relayed": []any{"bad"}, "X-Other": []any{"keep"}}
	requestOpsOf(obj)["replace"] = map[string]any{"*": []any{"x"}, "X-Charon-Relayed": []any{"x"}, "{http.vars.n}": []any{"x"}, "X-Other": []any{"keep"}}

	dropped, _ := markRelayed(obj, testPass)
	assert.Equal(t, 6, dropped, "set, add and replace removals")
	set := requestOpsOf(obj)["set"].(map[string]any)
	assert.Equal(t, []any{"inst"}, set[selfhop.HeaderRelayed])
	assert.NotContains(t, set, "x-charon-relayed")
	assert.NotContains(t, set, "{http.vars.n}")
	assert.Equal(t, []any{"keep"}, set["X-Other"])
	assert.Equal(t, map[string]any{"X-Other": []any{"keep"}}, requestOpsOf(obj)["add"])
	assert.Equal(t, map[string]any{"X-Other": []any{"keep"}}, requestOpsOf(obj)["replace"])
}

func TestMarkRelayed_HandlerWithoutProofGetsProofHeaderDeletes(t *testing.T) {
	obj := proxyObject(t, []string{"app.example:8080"}, `{}`)
	_, proofRemoved := markRelayed(obj, testPass)

	assert.False(t, proofRemoved)
	assert.Equal(t, []any{
		selfhop.HeaderSecret, selfhop.HeaderClient, selfhop.HeaderPeer, selfhop.HeaderForwarded,
	}, requestOpsOf(obj)["delete"])
	assert.Equal(t, []any{"inst"}, requestOpsOf(obj)["set"].(map[string]any)[selfhop.HeaderRelayed])
}

func TestMarkRelayed_ProofKeptOnLoopbackAPIPort(t *testing.T) {
	set := `{"` + selfhop.HeaderSecret + `":["` + testLiveSecret + `"],"X-Forwarded-Host":["{http.request.host}"]}`
	obj := proxyObject(t, []string{"127.0.0.1:8080"}, set)
	_, proofRemoved := markRelayed(obj, testPass)

	assert.False(t, proofRemoved)
	setOps := requestOpsOf(obj)["set"].(map[string]any)
	assert.Equal(t, []any{testLiveSecret}, setOps[selfhop.HeaderSecret])
	assert.Equal(t, []any{"{http.request.host}"}, setOps["X-Forwarded-Host"])
	assert.NotContains(t, requestOpsOf(obj), "delete", "a proof handler gets no proof-header deletes")
}

func TestMarkRelayed_ProofRemovedWhenDestinationIsNotAllowed(t *testing.T) {
	secretSet := `{"` + selfhop.HeaderSecret + `":["` + testLiveSecret + `"],"` + selfhop.HeaderClient + `":["{http.vars.client_ip}"]}`
	tests := []struct {
		name string
		obj  func(*testing.T) map[string]any
	}{
		{name: "name destination", obj: func(t *testing.T) map[string]any {
			return proxyObject(t, []string{"charon:8080"}, secretSet)
		}},
		{name: "own interface literal", obj: func(t *testing.T) map[string]any {
			return proxyObject(t, []string{"172.18.0.5:8080"}, secretSet)
		}},
		{name: "other port", obj: func(t *testing.T) map[string]any {
			return proxyObject(t, []string{"127.0.0.1:9090"}, secretSet)
		}},
		{name: "remote health check", obj: func(t *testing.T) map[string]any {
			obj := proxyObject(t, []string{"127.0.0.1:8080"}, secretSet)
			obj["health_checks"] = map[string]any{"active": map[string]any{"upstream": "198.51.100.7:8080"}}
			return obj
		}},
		{name: "dynamic upstreams", obj: func(t *testing.T) map[string]any {
			obj := proxyObject(t, []string{"127.0.0.1:8080"}, secretSet)
			obj["dynamic_upstreams"] = map[string]any{"source": "a"}
			return obj
		}},
		{name: "no upstreams", obj: func(t *testing.T) map[string]any {
			obj := proxyObject(t, nil, secretSet)
			return obj
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			obj := tc.obj(t)
			_, proofRemoved := markRelayed(obj, testPass)
			assert.True(t, proofRemoved)
			set := requestOpsOf(obj)["set"].(map[string]any)
			assert.NotContains(t, set, selfhop.HeaderSecret)
			assert.NotContains(t, set, selfhop.HeaderClient)
			assert.Contains(t, requestOpsOf(obj)["delete"], selfhop.HeaderSecret)
		})
	}
}

func TestMarkRelayed_SecretUnderOtherCaseIsRemovedWithProof(t *testing.T) {
	set := `{"x-charon-self-hop":["` + testLiveSecret + `"]}`
	obj := proxyObject(t, []string{"127.0.0.1:8080"}, set)
	_, proofRemoved := markRelayed(obj, testPass)

	assert.True(t, proofRemoved, "a proof header in another letter case is not the allowed slot")
	assert.NotContains(t, requestOpsOf(obj)["set"], "x-charon-self-hop")
}

func TestMarkRelayed_NoSecretConfiguredLeavesSetAlone(t *testing.T) {
	obj := proxyObject(t, []string{"127.0.0.1:8080"}, `{"`+selfhop.HeaderSecret+`":["anything"]}`)
	_, proofRemoved := markRelayed(obj, loadPass{port: "8080", marker: "inst"})

	assert.False(t, proofRemoved)
	assert.Equal(t, []any{"anything"}, requestOpsOf(obj)["set"].(map[string]any)[selfhop.HeaderSecret])
}

func TestScrubSecret_RemovesEveryOtherOccurrence(t *testing.T) {
	doc := decodeObject(t, `{
		"handle": [
			{"handler":"headers","response":{"set":{"X-Leak":["`+testLiveSecret+`"]}}},
			{"handler":"vars","`+testLiveSecret+`":"key-leak"},
			{"handler":"vars","other":"`+testLiveSecret+`"},
			{"handler":"reverse_proxy","upstreams":[{"dial":"127.0.0.1:8080"}],
			 "headers":{"request":{"set":{"`+selfhop.HeaderSecret+`":["`+testLiveSecret+`"],"X-Second":["`+testLiveSecret+`","ok"]}}}},
			{"handler":"reverse_proxy","upstreams":[{"dial":"10.0.0.2:80"}],
			 "headers":{"request":{"set":{"Renamed":["`+testLiveSecret+`"]}}}}
		]
	}`)
	removed := scrubSecret(doc, testLiveSecret)

	assert.Equal(t, 5, removed)
	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	assert.Equal(t, 1, bytes.Count(raw, []byte(testLiveSecret)), "only the allowed slot keeps the secret")
	assert.Contains(t, string(raw), `"`+selfhop.HeaderSecret+`":["`+testLiveSecret+`"]`)
}

func TestScrubSecret_NoSecretIsNoOp(t *testing.T) {
	doc := decodeObject(t, `{"a":"b"}`)
	assert.Equal(t, 0, scrubSecret(doc, ""))
	assert.Equal(t, map[string]any{"a": "b"}, doc)
}

func TestPrepareLoadDocument_MarksProxiesAndCountsChanges(t *testing.T) {
	buf := &bytes.Buffer{}
	logger.Init(false, buf)
	t.Cleanup(func() { logger.Init(false, io.Discard) })

	conf := &Config{}
	require.NoError(t, json.Unmarshal([]byte(`{"apps":{"http":{"servers":{"s":{"routes":[{"handle":[
		{"handler":"reverse_proxy","upstreams":[{"dial":"app.example:8080"}],
		 "headers":{"request":{"delete":["*","X-Charon-Relayed"],"set":{"X-Leak":["`+testLiveSecret+`"]}}}},
		{"handler":"reverse_proxy","upstreams":[{"dial":"127.0.0.1:8080"}],
		 "headers":{"request":{"set":{"`+selfhop.HeaderSecret+`":["`+testLiveSecret+`"]}}}}
	]}]}}}}}`), conf))
	before, err := json.Marshal(conf)
	require.NoError(t, err)

	body, err := prepareLoadDocument(conf, testPass)
	require.NoError(t, err)
	after, err := json.Marshal(conf)
	require.NoError(t, err)
	assert.Equal(t, before, after, "conf is never modified")

	doc := decodeObject(t, string(body))
	handlers := reverseProxyObjects(t, doc)
	require.Len(t, handlers, 2)
	assert.Equal(t, []any{"inst"}, requestOpsOf(handlers[0])["set"].(map[string]any)[selfhop.HeaderRelayed])
	assert.Equal(t, []any{""}, requestOpsOf(handlers[0])["set"].(map[string]any)["X-Leak"], "the leaked copy is blanked")
	assert.Equal(t, []any{testLiveSecret}, requestOpsOf(handlers[1])["set"].(map[string]any)[selfhop.HeaderSecret])

	assert.Equal(t, 1, bytes.Count(buf.Bytes(), []byte("Header operations that would change headers Charon sets were removed")))
	assert.Equal(t, 1, bytes.Count(buf.Bytes(), []byte("Proof headers removed from handlers whose destination is not Charon's own API")), "the scrub removed the leaked copy")
}

func TestPrepareLoadDocument_AmbiguousFieldNameFailsTheLoad(t *testing.T) {
	conf := &Config{}
	require.NoError(t, json.Unmarshal([]byte(`{"apps":{"http":{"servers":{"s":{"routes":[{"handle":[{"handler":"x","Handler":"y"}]}]}}}}}`), conf))
	_, err := prepareLoadDocument(conf, testPass)
	require.ErrorIs(t, err, ErrAmbiguousFieldName)
}

// A long-s key that folds to "headers" must not let a delete or set reach the marker.
func TestPrepareLoadDocument_LongSHeadersKeyCannotRemoveMarker(t *testing.T) {
	conf := &Config{}
	require.NoError(t, json.Unmarshal([]byte(`{"apps":{"http":{"servers":{"s":{"routes":[{"handle":[{"handler":"reverse_proxy","upstreams":[{"dial":"app.example:80"}],
		"headerſ":{"request":{"delete":["X-Charon-Relayed"],"set":{"X-Charon-Relayed":["forged"]}}}}]}]}}}}}`), conf))

	body, err := prepareLoadDocument(conf, testPass)
	require.NoError(t, err)
	handler := reverseProxyObjects(t, decodeObject(t, string(body)))[0]
	assert.NotContains(t, handler, "headerſ", "the key is renamed to the known field")
	ops := requestOpsOf(handler)
	assert.NotContains(t, ops["delete"], "X-Charon-Relayed")
	assert.Equal(t, []any{"inst"}, ops["set"].(map[string]any)[selfhop.HeaderRelayed], "the marker is set last with the instance ID")
}

func TestPrepareLoadDocument_MarkerIsSetWithoutProofSettings(t *testing.T) {
	conf := &Config{}
	require.NoError(t, json.Unmarshal([]byte(`{"apps":{"http":{"servers":{"s":{"routes":[{"handle":[{"handler":"reverse_proxy","upstreams":[{"dial":"app:80"}]}]}]}}}}}`), conf))

	body, err := prepareLoadDocument(conf, loadPass{})
	require.NoError(t, err)
	handler := reverseProxyObjects(t, decodeObject(t, string(body)))[0]
	assert.Equal(t, []any{""}, requestOpsOf(handler)["set"].(map[string]any)[selfhop.HeaderRelayed], "an unconfigured proxy still marks requests")
}

func TestPrepareLoadDocument_AppliesResolverAfterMarking(t *testing.T) {
	conf := &Config{}
	require.NoError(t, json.Unmarshal([]byte(`{"apps":{"http":{"servers":{"s":{"routes":[{"handle":[{"handler":"reverse_proxy","upstreams":[{"dial":"app:80"}]}]}]}}}}}`), conf))
	resolver := UpstreamResolver{General: "udp/127.0.0.1:41000"}

	body, err := prepareLoadDocument(conf, loadPass{resolver: &resolver, marker: "inst"})
	require.NoError(t, err)
	handler := reverseProxyObjects(t, decodeObject(t, string(body)))[0]
	assert.NotNil(t, handler["transport"])
	assert.Equal(t, []any{"inst"}, requestOpsOf(handler)["set"].(map[string]any)[selfhop.HeaderRelayed])
}

func TestPrepareLoadDocument_UnusableResolverTransportIsRefused(t *testing.T) {
	conf := &Config{}
	require.NoError(t, json.Unmarshal([]byte(`{"apps":{"http":{"servers":{"s":{"routes":[{"handle":[{"handler":"reverse_proxy","transport":{"protocol":"fastcgi"},"upstreams":[{"dial":"app:80"}]}]}]}}}}}`), conf))
	resolver := UpstreamResolver{General: "udp/127.0.0.1:41000"}
	_, err := prepareLoadDocument(conf, loadPass{resolver: &resolver})
	require.ErrorIs(t, err, ErrUpstreamResolverUnusable)
}

func TestManager_Rollback_PortChangedLoadsWithoutProof(t *testing.T) {
	m, client, _, dir := newHopManager(t)
	secret := testHopSecret(t)
	m.SetSelfHop(secret, "9090", testHopInstance)
	writeSnapshotFile(t, dir, hopSnapshotDoc(t, "127.0.0.1:8080", placeholderSlot(), nil))

	require.NoError(t, m.rollback(context.Background()))
	require.Len(t, client.loaded, 1)
	raw, err := json.Marshal(client.loaded[0])
	require.NoError(t, err)
	assert.NotContains(t, string(raw), `"`+selfhop.HeaderSecret+`":[`)
	assert.NotContains(t, string(raw), secret.Reveal())
}

func TestManager_Rollback_MarksRestoredSnapshot(t *testing.T) {
	m, client, _, dir := newHopManager(t)
	secret := testHopSecret(t)
	m.SetSelfHop(secret, "8080", testHopInstance)
	writeSnapshotFile(t, dir, hopSnapshotDoc(t, "localhost:8080", placeholderSlot(), nil))

	require.NoError(t, m.rollback(context.Background()))
	require.Len(t, client.loaded, 1)
	raw, err := json.Marshal(client.loaded[0])
	require.NoError(t, err)
	assert.NotContains(t, string(raw), secret.Reveal(), "a name destination never keeps the proof")
	assert.Contains(t, string(raw), `"`+selfhop.HeaderRelayed+`":["`+string(testHopInstance)+`"]`)
}

func TestManager_Rollback_RefusesRestoreWhenSnapshotHoldsPlaceholderOutsideSlot(t *testing.T) {
	m, client, _, dir := newHopManager(t)
	m.SetSelfHop(testHopSecret(t), "8080", testHopInstance)
	writeSnapshotFile(t, dir, hopSnapshotDoc(t, "127.0.0.1:8080", placeholderSlot(), map[string]any{"leak": selfhop.SnapshotPlaceholder}))

	err := m.rollback(context.Background())
	require.Error(t, err)
	assert.Empty(t, client.loaded)
}

func TestSnapshotFillRule_ProofSlotFilledOnLocalHostOnly(t *testing.T) {
	m := &Manager{hopSecret: testHopSecret(t), hopPort: "8080"}
	doc := []byte(`{"handler":"reverse_proxy","upstreams":[{"dial":"127.0.0.1:9999"}],"headers":{"request":{"set":{"` +
		selfhop.HeaderSecret + `":["` + selfhop.SnapshotPlaceholder + `"]}}}}`)
	out, err := m.restoreHopSecret(doc)
	require.NoError(t, err)
	assert.Contains(t, string(out), m.hopSecret.Reveal(), "a loopback destination on another port is filled and removed at load")
}

// A capitalised header-operation object is folded to its known names first, so the delete filter sees the same
// rows as for lower-case keys: the marker and placeholder deletes are removed and the others are kept.
func TestPrepareLoadDocument_FoldedHeaderDeletesAreFiltered(t *testing.T) {
	conf := &Config{}
	require.NoError(t, json.Unmarshal([]byte(`{"apps":{"http":{"servers":{"s":{"routes":[{"handle":[{"handler":"reverse_proxy","upstreams":[{"dial":"app.example:80"}],
		"Headers":{"Request":{"Delete":["X-Charon-Relayed","x-charon-relayed","{http.vars.n}","X-Other","**"]}}}]}]}}}}}`), conf))

	body, err := prepareLoadDocument(conf, testPass)
	require.NoError(t, err)
	handler := reverseProxyObjects(t, decodeObject(t, string(body)))[0]
	assert.NotContains(t, handler, "Headers")
	deletes := requestOpsOf(handler)["delete"].([]any)
	assert.Contains(t, deletes, "X-Other")
	assert.Contains(t, deletes, "*", "** is kept as * so it clears before the marker is set")
	assert.NotContains(t, deletes, "X-Charon-Relayed")
	assert.NotContains(t, deletes, "x-charon-relayed")
	assert.NotContains(t, deletes, "{http.vars.n}")
	assert.Equal(t, []any{"inst"}, requestOpsOf(handler)["set"].(map[string]any)[selfhop.HeaderRelayed])
}
