package services

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

// dispKind is what a clone must do with one field of its source.
type dispKind int

const (
	dispCopied dispKind = iota // the clone holds the source's value
	dispZero                   // the clone holds the zero value
	dispFresh                  // the clone holds a new, non-zero value that differs from the source
	dispIs                     // the clone holds exactly the value given in the disposition
	dispCloned                 // a nested slice; the caller checks it with its own clone function
)

// disposition is the recorded decision for one field of a cloned model.
type disposition struct {
	kind  dispKind
	value any
}

func copied() disposition       { return disposition{kind: dispCopied} }
func zeroed() disposition       { return disposition{kind: dispZero} }
func fresh() disposition        { return disposition{kind: dispFresh} }
func is(value any) disposition  { return disposition{kind: dispIs, value: value} }
func clonedNested() disposition { return disposition{kind: dispCloned} }

var timeType = reflect.TypeOf(time.Time{})

// fillWithDistinctValues sets every field of the struct that p points to a distinct non-zero value. Pointers to
// structs (associations) are set to a zero struct, and a slice gets one zero element.
func fillWithDistinctValues(p any) {
	v := reflect.ValueOf(p).Elem()
	var n uint8
	for i := range v.NumField() {
		n++
		setDistinct(v.Field(i), n)
	}
}

func setDistinct(f reflect.Value, n uint8) {
	switch f.Kind() {
	case reflect.String:
		f.SetString(fmt.Sprintf("value-%d", n))
	case reflect.Bool:
		f.SetBool(true)
	case reflect.Int:
		f.SetInt(int64(n))
	case reflect.Uint:
		f.SetUint(uint64(n))
	case reflect.Slice:
		if f.Type().Elem().Kind() == reflect.Uint8 {
			f.SetBytes([]byte{n})
			return
		}
		f.Set(reflect.MakeSlice(f.Type(), 1, 1))
	case reflect.Pointer:
		elem := reflect.New(f.Type().Elem())
		if elem.Elem().Kind() != reflect.Struct {
			setDistinct(elem.Elem(), n)
		}
		f.Set(elem)
	case reflect.Struct:
		if f.Type() != timeType {
			panic(fmt.Sprintf("fillWithDistinctValues: no rule for struct %s", f.Type()))
		}
		f.Set(reflect.ValueOf(time.Date(2026, 1, int(n), 0, 0, 0, 0, time.UTC)))
	default:
		panic(fmt.Sprintf("fillWithDistinctValues: no rule for %s", f.Type()))
	}
}

// assertCloneDisposition fails for every field of T that has no recorded disposition, for every recorded disposition
// without a field, and for every field whose value in clone differs from its recorded disposition.
func assertCloneDisposition[T any](t *testing.T, src, clone T, want map[string]disposition) {
	t.Helper()
	srcV := reflect.ValueOf(src)
	cloneV := reflect.ValueOf(clone)
	typ := srcV.Type()

	seen := make(map[string]bool, typ.NumField())
	for i := range typ.NumField() {
		name := typ.Field(i).Name
		seen[name] = true
		d, ok := want[name]
		if !ok {
			t.Errorf("%s.%s has no recorded clone disposition: decide copied, reset or cloned in the clone function and in this test", typ.Name(), name)
			continue
		}
		s, c := srcV.Field(i), cloneV.Field(i)
		switch d.kind {
		case dispCopied:
			require.False(t, s.IsZero(), "%s.%s must be filled by the fixture to prove the copy", typ.Name(), name)
			assert.True(t, reflect.DeepEqual(s.Interface(), c.Interface()), "%s.%s must be copied", typ.Name(), name)
		case dispZero:
			assert.True(t, c.IsZero(), "%s.%s must be reset to its zero value, got %v", typ.Name(), name, c.Interface())
		case dispFresh:
			assert.False(t, c.IsZero(), "%s.%s must be a new value", typ.Name(), name)
			assert.False(t, reflect.DeepEqual(s.Interface(), c.Interface()), "%s.%s must differ from the source", typ.Name(), name)
		case dispIs:
			assert.Equal(t, d.value, c.Interface(), "%s.%s", typ.Name(), name)
		case dispCloned:
			// Checked by the caller with the nested clone function.
		}
	}
	for name := range want {
		if !seen[name] {
			t.Errorf("%s has no field %s: remove its recorded clone disposition", typ.Name(), name)
		}
	}
}

// TestCloneForDuplicate_FieldDispositions (B-T3a) pins what happens to every ProxyHost field. A field added later
// fails here until its disposition is recorded.
func TestCloneForDuplicate_FieldDispositions(t *testing.T) {
	var src models.ProxyHost
	fillWithDistinctValues(&src)

	clone := cloneForDuplicate(&src, "given name", "copy.given.example.com")

	assertCloneDisposition(t, src, clone, map[string]disposition{
		// Identity, ownership and state: reset.
		"ID":                   zeroed(),
		"UUID":                 fresh(),
		"CreatedAt":            zeroed(),
		"UpdatedAt":            zeroed(),
		"Name":                 is("given name"),
		"DomainNames":          is("copy.given.example.com"),
		"Enabled":              zeroed(),
		"AdvancedConfigBackup": zeroed(),
		// Associations: the referenced rows are never upserted through the copy.
		"Certificate":           zeroed(),
		"AccessList":            zeroed(),
		"SecurityHeaderProfile": zeroed(),
		"DNSProvider":           zeroed(),
		"ProxyGroup":            zeroed(),
		// Nested rows: checked by TestCloneLocationsForDuplicate_FieldDispositions.
		"Locations": clonedNested(),
		// Everything else is configuration and is copied.
		"PathPrefix":              copied(),
		"ForwardScheme":           copied(),
		"ForwardHost":             copied(),
		"ForwardPort":             copied(),
		"SSLForced":               copied(),
		"HTTP2Support":            copied(),
		"HSTSEnabled":             copied(),
		"HSTSSubdomains":          copied(),
		"BlockExploits":           copied(),
		"BlockExploitsMonitor":    copied(),
		"WebsocketSupport":        copied(),
		"Application":             copied(),
		"CertificateID":           copied(),
		"AccessListID":            copied(),
		"AdvancedConfig":          copied(),
		"ForwardAuthEnabled":      copied(),
		"BasicAuthEnabled":        copied(),
		"BasicAuthUsername":       copied(),
		"BasicAuthPasswordHash":   copied(),
		"BasicAuthPasswordSet":    copied(),
		"WAFDisabled":             copied(),
		"SecurityHeaderProfileID": copied(),
		"SecurityHeadersEnabled":  copied(),
		"SecurityHeadersCustom":   copied(),
		"EnableStandardHeaders":   copied(),
		"DNSProviderID":           copied(),
		"UseDNSChallenge":         copied(),
		"ProxyGroupID":            copied(),
	})
	assert.Len(t, clone.Locations, len(src.Locations))
}

// TestCloneLocationsForDuplicate_FieldDispositions (B-T3b) pins what happens to every Location field.
func TestCloneLocationsForDuplicate_FieldDispositions(t *testing.T) {
	var src models.Location
	fillWithDistinctValues(&src)

	clone := cloneLocationsForDuplicate([]models.Location{src})
	require.Len(t, clone, 1)

	assertCloneDisposition(t, src, clone[0], map[string]disposition{
		"ID":            zeroed(),
		"UUID":          fresh(),
		"ProxyHostID":   zeroed(),
		"CreatedAt":     zeroed(),
		"UpdatedAt":     zeroed(),
		"Path":          copied(),
		"ForwardScheme": copied(),
		"ForwardHost":   copied(),
		"ForwardPort":   copied(),
	})
}

// TestCloneIconForDuplicate_FieldDispositions (B-T3c) pins what happens to every ProxyHostIcon field.
func TestCloneIconForDuplicate_FieldDispositions(t *testing.T) {
	var src models.ProxyHostIcon
	fillWithDistinctValues(&src)

	clone := cloneIconForDuplicate(&src, 77)

	assertCloneDisposition(t, src, clone, map[string]disposition{
		"ID":          zeroed(),
		"UUID":        fresh(),
		"ProxyHostID": is(uint(77)),
		"ProxyHost":   zeroed(),
		"Source":      copied(),
		"Data":        copied(),
		"SHA256":      copied(),
		"SourceRef":   copied(),
		"LucideName":  copied(),
		"FgColor":     copied(),
		"BgColor":     copied(),
		"Emoji":       copied(),
		"CreatedAt":   zeroed(),
		"UpdatedAt":   zeroed(),
	})
}
