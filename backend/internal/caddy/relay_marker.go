package caddy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/security/selfhop"
)

// ErrAmbiguousFieldName is returned when one object holds two keys that differ only in
// letter case and name the same field. Caddy would pick one of them, so the document is refused.
var ErrAmbiguousFieldName = errors.New("field name appears more than once in different letter case")

// knownFieldNames are the lower-case names of the Caddy fields Charon reads or
// writes. Caddy decodes module JSON with the same simple case folding as
// encoding/json, so a key that folds to one of these names reaches that field and
// must be renamed to it before any check reads it. The fold is applied to every
// object, so user `vars` keys that match a known name (for example "Port") are
// renamed too.
var knownFieldNames = map[string]struct{}{
	"handler": {}, "routes": {}, "handle": {}, "match": {}, "headers": {}, "request": {},
	"response": {}, "set": {}, "add": {}, "delete": {}, "replace": {}, "upstreams": {},
	"dial": {}, "dynamic_upstreams": {}, "transport": {}, "protocol": {}, "resolver": {},
	"addresses": {}, "versions": {}, "network_proxy": {}, "forward_proxy_url": {},
	"health_checks": {}, "active": {}, "upstream": {}, "port": {},
}

// headerOpNames are the keys whose values are maps of header names. Their keys are
// header names, never Caddy fields, so they are not folded.
var headerOpNames = map[string]struct{}{"set": {}, "add": {}, "replace": {}}

// proofHeaderNames are the request headers a proof-carrying route sets. A route
// without proof has them removed.
var proofHeaderNames = []string{
	selfhop.HeaderSecret, selfhop.HeaderClient, selfhop.HeaderPeer, selfhop.HeaderForwarded,
	"X-Forwarded-Proto", "X-Forwarded-Host",
}

// deleteAllPattern is Caddy's header delete pattern that clears every request header
// before the add and set operations run.
const deleteAllPattern = "*"

// loadPass carries what the load pass needs for one configuration load.
type loadPass struct {
	// resolver is the upstream name answerer, nil when none is running.
	resolver *UpstreamResolver
	// reserved are the listener ports Charon uses for itself, read for the resolver.
	reserved map[int]struct{}
	// secret is the live hop secret, "" when self-hop is off.
	secret string
	// port is the port the API listens on.
	port string
	// marker is the relay marker value: the instance ID of this process.
	marker string
}

// NormalizeFieldNames folds the letter case of known Caddy field names in a decoded
// JSON document, in place. A key that folds to a known name is renamed to it. Two keys
// that fold to the same name in one object make the document ambiguous, and it is refused.
// Keys of header-operation maps are header names and are left as they are.
func NormalizeFieldNames(doc any) error {
	return normalizeFieldNames(doc, "")
}

func normalizeFieldNames(node any, parentKey string) error {
	switch v := node.(type) {
	case map[string]any:
		if _, isHeaderOps := headerOpNames[parentKey]; !isHeaderOps {
			if err := foldObjectKeys(v); err != nil {
				return err
			}
		}
		for key, child := range v {
			if err := normalizeFieldNames(child, key); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range v {
			if err := normalizeFieldNames(child, parentKey); err != nil {
				return err
			}
		}
	}
	return nil
}

// knownFieldName returns the known field name that key folds to, and whether there is one.
// The comparison is strings.EqualFold, which uses the same simple folding as encoding/json,
// so "headerſ" (with a long s) matches "headers". No two known names fold to each other,
// so the result does not depend on map order.
func knownFieldName(key string) (string, bool) {
	if _, ok := knownFieldNames[key]; ok {
		return key, true
	}
	for name := range knownFieldNames {
		if strings.EqualFold(key, name) {
			return name, true
		}
	}
	return "", false
}

// eachObject calls visit for every object in a decoded document. visit cannot fail, so the
// walk cannot fail either.
func eachObject(doc any, visit func(map[string]any)) {
	_ = walkObjects(doc, func(obj map[string]any) error {
		visit(obj)
		return nil
	})
}

// foldCase returns the comparison form of a string: a delete pattern and a header name are
// both folded with it before they are matched. It applies upper-case then lower-case mapping,
// so both sides fold the way encoding/json does, and a non-ASCII letter that folds to an
// ASCII one still matches.
func foldCase(s string) string {
	return strings.ToLower(strings.ToUpper(s))
}

// foldObjectKeys renames every key of obj that folds to a known field name.
func foldObjectKeys(obj map[string]any) error {
	folded := make(map[string]any, len(obj))
	for key, value := range obj {
		name, known := knownFieldName(key)
		if !known {
			name = key
		}
		if _, dup := folded[name]; dup {
			return ErrAmbiguousFieldName
		}
		folded[name] = value
	}
	clear(obj)
	for key, value := range folded {
		obj[key] = value
	}
	return nil
}

// prepareLoadDocument returns the encoded configuration that is loaded into Caddy. It
// works on a copy of conf, so conf is never modified. The steps are:
//
//  1. NormalizeFieldNames, so every later check sees each field under its known name.
//  2. Each reverse_proxy handler gets the relay marker. Header operations that could
//     change or remove the marker are removed from it.
//  3. A handler that does not carry the live hop secret for Charon's own API loses
//     the hop headers, so an advanced configuration cannot supply them.
//  4. A handler that carries the live secret keeps it only when every destination is
//     a loopback literal on the API port. Otherwise the proof headers are removed.
//  5. The live secret is removed from every other place in the document.
//  6. The upstream resolver is applied, when one is running.
//
// The counts of changes are logged once per load.
func prepareLoadDocument(conf *Config, p loadPass) ([]byte, error) {
	raw, err := json.Marshal(conf)
	if err != nil {
		return nil, fmt.Errorf("marshal config: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc any
	if err = dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("decode config copy: %w", err)
	}
	if err = NormalizeFieldNames(doc); err != nil {
		return nil, fmt.Errorf("normalize config field names: %w", err)
	}

	dropped, proofRemoved := 0, 0
	eachObject(doc, func(obj map[string]any) {
		if obj["handler"] != "reverse_proxy" {
			return
		}
		d, removed := markRelayed(obj, p)
		dropped += d
		if removed {
			proofRemoved++
		}
	})
	scrubbed := scrubSecret(doc, p.secret)

	if dropped > 0 {
		logger.Log().WithField("count", dropped).Warn("Header operations that would change headers Charon sets were removed")
	}
	if proofRemoved+scrubbed > 0 {
		logger.Log().WithField("count", proofRemoved+scrubbed).Error("Proof headers removed from handlers whose destination is not Charon's own API")
	}

	if p.resolver != nil {
		if resolverErr := ApplyUpstreamResolver(doc, *p.resolver, p.reserved); resolverErr != nil {
			return nil, resolverErr
		}
	}
	body, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("marshal loaded config: %w", err)
	}
	return body, nil
}

// markRelayed applies steps 2 to 4 of prepareLoadDocument to one reverse_proxy
// handler. It returns the number of header operations removed and whether proof
// headers were removed because the destination is not Charon's own API.
func markRelayed(h map[string]any, p loadPass) (dropped int, proofRemoved bool) {
	set := requestOpsMap(h, "set")
	hasProof := false
	if p.secret != "" && carriesLiveSecret(set, p.secret) {
		if proofSlotIsAllowed(set, p.secret) && handlerProofAllowed(h, p.port) {
			hasProof = true
		} else {
			removeProofHeaders(set)
			proofRemoved = true
		}
	}

	set[selfhop.HeaderRelayed] = []any{p.marker}
	request := requestOps(h)
	dropped += filterDeleteOps(request)
	dropped += filterHeaderMap(requestOpsMap(h, "set"), false)
	dropped += filterHeaderMap(requestOpsMap(h, "add"), false)
	dropped += filterHeaderMap(requestOpsMap(h, "replace"), true)

	if !hasProof {
		appendDeletes(request, proofHeaderNames[:4])
	}
	return dropped, proofRemoved
}

// requestOps returns the headers.request object of a handler, creating it when absent.
func requestOps(h map[string]any) map[string]any {
	headers := ensureMap(h, "headers")
	return ensureMap(headers, "request")
}

// requestOpsMap returns the header map named op ("set", "add" or "replace") of a handler's request headers.
func requestOpsMap(h map[string]any, op string) map[string]any {
	return ensureMap(requestOps(h), op)
}

// ensureMap returns obj[key] as a map, creating an empty map when it is missing or of another type.
func ensureMap(obj map[string]any, key string) map[string]any {
	if m, ok := obj[key].(map[string]any); ok {
		return m
	}
	m := make(map[string]any)
	obj[key] = m
	return m
}

// carriesLiveSecret reports whether a header-set map holds the live secret under any letter case of the proof header.
func carriesLiveSecret(set map[string]any, secret string) bool {
	for key, value := range set {
		if strings.EqualFold(key, selfhop.HeaderSecret) && containsValue(value, secret) {
			return true
		}
	}
	return false
}

// proofSlotIsAllowed reports whether the proof header holds the live secret under its exact name, as the only value.
func proofSlotIsAllowed(set map[string]any, secret string) bool {
	values, ok := set[selfhop.HeaderSecret].([]any)
	return ok && len(values) == 1 && values[0] == secret
}

// containsValue reports whether a header value list holds the given string.
func containsValue(value any, want string) bool {
	values, ok := value.([]any)
	if !ok {
		return false
	}
	for _, v := range values {
		if s, ok := v.(string); ok && s == want {
			return true
		}
	}
	return false
}

// removeProofHeaders deletes every proof header from a header-set map, whatever its letter case.
func removeProofHeaders(set map[string]any) {
	for key := range set {
		for _, name := range proofHeaderNames {
			if strings.EqualFold(key, name) {
				delete(set, key)
				break
			}
		}
	}
}

// handlerProofAllowed reports whether every destination of a reverse_proxy handler is a
// loopback literal on the API port, and there is at least one. Dynamic upstreams are
// chosen at run time, so they never qualify.
func handlerProofAllowed(h map[string]any, port string) bool {
	if HasDynamicUpstreams(h) {
		return false
	}
	dials := 0
	err := WalkAdvancedDials(h, func(dial string) error {
		dials++
		if !proofDialAllowed(dial, port) {
			return errProofDialRefused
		}
		return nil
	})
	return err == nil && dials > 0
}

// errProofDialRefused stops the destination walk at the first destination that cannot carry proof.
var errProofDialRefused = errors.New("destination cannot carry proof")

// filterDeleteOps rewrites a handler's delete list in place. "*" is kept and "**" becomes "*".
// Any other entry that would delete the relay marker, or that names a placeholder, is removed.
// It returns the number of entries removed.
func filterDeleteOps(request map[string]any) int {
	list, ok := request["delete"].([]any)
	if !ok {
		return 0
	}
	kept := make([]any, 0, len(list))
	dropped := 0
	markerFolded := foldCase(selfhop.HeaderRelayed)
	for _, raw := range list {
		name, ok := raw.(string)
		if !ok {
			kept = append(kept, raw)
			continue
		}
		switch {
		case name == deleteAllPattern:
			kept = append(kept, name)
		case name == deleteAllPattern+deleteAllPattern:
			// Caddy's "**" matches every field after the set operations, which would remove the marker.
			// As "*" it clears the headers before them, so the marker is set afterwards.
			kept = append(kept, deleteAllPattern)
		case strings.Contains(name, "{"), caddyDeleteMatches(foldCase(name), markerFolded):
			dropped++
		default:
			kept = append(kept, name)
		}
	}
	request["delete"] = kept
	return dropped
}

// caddyDeleteMatches mirrors Caddy's delete matcher for one lower-cased pattern against one
// lower-cased field name: "*x*" matches a field containing x, "*x" a field ending in x, "x*"
// a field starting with x, and any other pattern an exact match.
func caddyDeleteMatches(pattern, field string) bool {
	if len(pattern) >= 2 && strings.HasPrefix(pattern, "*") && strings.HasSuffix(pattern, "*") {
		return strings.Contains(field, pattern[1:len(pattern)-1])
	}
	if strings.HasPrefix(pattern, "*") {
		return strings.HasSuffix(field, pattern[1:])
	}
	if strings.HasSuffix(pattern, "*") {
		return strings.HasPrefix(field, pattern[:len(pattern)-1])
	}
	return field == pattern
}

// filterHeaderMap removes the entries of a set, add or replace map that could change the
// relay marker or that name a placeholder. A key equal to the marker in another letter case
// is removed. For replace, every key equal to the marker is removed too, as are the "*" key
// (which applies to every field) and placeholder keys. It returns the number removed.
func filterHeaderMap(ops map[string]any, replace bool) int {
	dropped := 0
	for key := range ops {
		drop := strings.Contains(key, "{")
		if strings.EqualFold(key, selfhop.HeaderRelayed) && (replace || key != selfhop.HeaderRelayed) {
			drop = true
		}
		if replace && key == deleteAllPattern {
			drop = true
		}
		if drop {
			delete(ops, key)
			dropped++
		}
	}
	return dropped
}

// appendDeletes adds header names to a handler's delete list.
func appendDeletes(request map[string]any, names []string) {
	list, _ := request["delete"].([]any)
	for _, name := range names {
		list = append(list, name)
	}
	request["delete"] = list
}

// scrubSecret removes the live secret from every place in the document except the proof
// header slot of a reverse_proxy handler, which step 4 has already allowed. It returns the
// number of removals.
func scrubSecret(doc any, secret string) int {
	if secret == "" {
		return 0
	}
	type kept struct {
		set   map[string]any
		value []any
	}
	var slots []kept
	_ = walkObjects(doc, func(obj map[string]any) error {
		if obj["handler"] != "reverse_proxy" {
			return nil
		}
		set := requestOpsMap(obj, "set")
		if proofSlotIsAllowed(set, secret) {
			slots = append(slots, kept{set: set, value: set[selfhop.HeaderSecret].([]any)})
			delete(set, selfhop.HeaderSecret)
		}
		return nil
	})
	removed := scrubNode(doc, secret)
	for _, slot := range slots {
		slot.set[selfhop.HeaderSecret] = slot.value
	}
	return removed
}

// scrubNode removes every key and string value that contains secret, and blanks every
// array element that does. It returns the number of removals.
func scrubNode(node any, secret string) int {
	removed := 0
	switch x := node.(type) {
	case map[string]any:
		for key, child := range x {
			if strings.Contains(key, secret) {
				delete(x, key)
				removed++
				continue
			}
			if s, ok := child.(string); ok && strings.Contains(s, secret) {
				delete(x, key)
				removed++
				continue
			}
			removed += scrubNode(child, secret)
		}
	case []any:
		for i, child := range x {
			if s, ok := child.(string); ok && strings.Contains(s, secret) {
				x[i] = ""
				removed++
				continue
			}
			removed += scrubNode(child, secret)
		}
	}
	return removed
}
