package caddy

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"regexp"
	"regexp/syntax"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/caddy/caddymatchtest"
	"github.com/styxworks/charon/backend/internal/models"
)

// filterSample is one request in the corpus. Target is the raw request target, query included.
type filterSample struct {
	method, target, ua, ref string
}

func (s filterSample) name() string {
	name := strings.TrimSpace(s.method + " " + s.target)
	if s.ua != "" {
		name += " ua=" + s.ua
	}
	if s.ref != "" {
		name += " ref=" + s.ref
	}
	return name
}

// requestFilterBlockedSamples are requests the filter must refuse. The rows include mixes of literal, encoded and
// double-encoded characters, and a probe for each category.
var requestFilterBlockedSamples = []filterSample{
	{"", "/?f=..%2f..%2fetc%2fpasswd", "", ""}, {"", "/%252e%252e%252fetc", "", ""}, {"", "/?q=%3Cscript%3E", "", ""}, {"", "/?id=1+union+select+1", "", ""}, {"", "/?h=%24(whoami)", "", ""}, {"", "/", "sqlmap/1.8", ""}, {"", "/", "${jndi:ldap://x/a}", ""}, {"TRACE", "/", "", ""}, {"TRACK", "/", "", ""}, {"", "/f?n=a%00.jpg", "", ""}, {"", "/f?n=a%2500", "", ""},
	{"", "/a/../../etc/passwd", "", ""}, {"", "/x?f=..%2f..%2fetc", "", ""}, {"", "/%2e%2e/%2e%2e/x", "", ""}, {"", "/x?f=%252e%252e%252f", "", ""}, {"", "/a/..", "", ""}, {"", "/x?f=.%2e/", "", ""}, {"", "/x?f=%2e./etc", "", ""}, {"", "/x?f=..%5c..%5cwin", "", ""}, {"", "/x?f=%2E%2E%2F", "", ""}, {"", "/x?f=..%255c", "", ""},
	{"", "/.env", "", ""}, {"", "/.env.production", "", ""}, {"", "/.git/config", "", ""}, {"", "/app/.aws/credentials", "", ""}, {"", "/a/b/.git/HEAD", "", ""}, {"", "/wp-config.php.bak", "", ""}, {"", "/%2egit/config", "", ""}, {"", "/x/etc/passwd", "", ""},
	{"", "/", "sqlmap/1.8#stable", ""}, {"", "/", "Mozilla/5.0 zgrab/0.x", ""}, {"", "/", "Nuclei - Open-source project", ""}, {"", "/", "Fuzz Faster U Fool v2.1", ""}, {"", "/", "Mozilla/5.00 (Nikto/2.5.0)", ""}, {"", "/", "Mozilla/5.0 (compatible; Nmap Scripting Engine)", ""}, {"", "/", "() { :; }; /bin/bash -c id", ""}, {"", "/", "", "() { :; }; echo"}, {"", "/", "", "${jndi:ldap://x/a}"},
	{"", "/?x=%24%7Bjndi:ldap://a/b%7D", "", ""}, {"", "/?x=$%7Bjndi:ldap://a%7D", "", ""}, {"", "/?x=%24{jndi:ldap://a}", "", ""}, {"", "/?x=%24%7B%3A%3A-j%7Dndi", "", ""}, {"", "/?x=%24%7B:%3A-j}", "", ""}, {"", "/?x=%2524%257Bjndi", "", ""},
	{"", "/s?h=x;cat%20/etc/passwd", "", ""}, {"", "/s?h=x%3bcat+/etc/passwd", "", ""}, {"", "/s?h=$(whoami)", "", ""}, {"", "/s?h=%24(whoami)", "", ""}, {"", "/s?h=$%28whoami%29", "", ""}, {"", "/s?h=%24%28id%29", "", ""}, {"", "/s?h=%60id%60", "", ""}, {"", "/s?h=`id`", "", ""}, {"", "/s?h=%60id`", "", ""}, {"", "/s?h=a%7Cid%20", "", ""}, {"", "/s?h=a|id+-a", "", ""}, {"", "/s?h=a&%26id+-a", "", ""}, {"", "/s?h=a%26&id+-a", "", ""}, {"", "/cgi-bin/x?/bin/sh", "", ""}, {"", "/x?c=%2fbin%2fbash", "", ""}, {"", "/x?c=/bin%2fsh", "", ""}, {"", "/x?c=cmd.exe", "", ""}, {"", "/x?c=cmd%2eexe", "", ""}, {"", "/x?c=$IFS", "", ""}, {"", "/x?c=%24%7BIFS%7D", "", ""},
	{"", "/s?id=1%20UNION%20ALL%20SELECT%201,2", "", ""}, {"", "/s?id=1+union+select+null", "", ""}, {"", "/s?id=1+union+select(1)", "", ""}, {"", "/s?id=1'%20or%201=1", "", ""}, {"", "/s?id=1%27+OR+%271%27%3D%271", "", ""}, {"", "/s?id=1%27+OR+'1'=%271", "", ""}, {"", "/s?id=1'+or+1%3d1", "", ""}, {"", "/s?q=1;drop%20table%20users", "", ""}, {"", "/s?q=1%3bdrop+table+users", "", ""}, {"", "/s?id=1+and+sleep(5)", "", ""}, {"", "/s?q=SLEEP%285%29", "", ""}, {"", "/s?id=1/**/union/**/select/**/1", "", ""}, {"", "/s?id=1%2f%2a%2a%2funion+select+1", "", ""}, {"", "/s?q=information_schema.tables", "", ""}, {"", "/s?q=1+waitfor+delay+'0:0:5'", "", ""},
	{"", "/s?q=%3Cscript%3Ealert(1)%3C/script%3E", "", ""}, {"", "/s?q=<svg/onload=alert(1)>", "", ""}, {"", "/s?q=%3Csvg%2Fonload%3Dalert(1)", "", ""}, {"", "/s?q=<script%3Ealert(1)", "", ""}, {"", "/s?q=%3c/script>", "", ""}, {"", "/s?u=javascript:alert(1)", "", ""}, {"", "/s?u=javascript%3Aalert(1)", "", ""}, {"", "/s?q=%22%20onerror%3Dalert(1)", "", ""}, {"", "/s?q=%22+onerror=alert(1)", "", ""}, {"", "/s?q='+onload%3dalert(1)", "", ""}, {"", "/s?q=document.cookie", "", ""}, {"", "/s?q=%253Cscript%253E", "", ""},
}

// requestFilterFalsePositiveSamples are ordinary requests the rules refuse on purpose. Asserting them keeps every rule
// change deliberate. They are listed in the documentation in plain words.
var requestFilterFalsePositiveSamples = []filterSample{
	{"", "/announce?info_hash=%00%12%34%56%78%9a%bc%de%f0%12%34&port=6881", "BitTorrent/7.10", ""},
	{"", "/search?q=List<Object>", "Mozilla/5.0", ""},
	{"", "/files/Volume%201.../", "Mozilla/5.0", ""},
	{"", "/files/rootfs/etc/passwd", "Mozilla/5.0", ""},
	{"", "/login?next=../dashboard", "Mozilla/5.0", ""},
	{"", "/search?q=union+select", "Mozilla/5.0", ""},
	{"", "/search?q=javascript:", "Mozilla/5.0", ""},
	{"", "/adminer?sql=%2500", "Mozilla/5.0", ""},
	{"", "/", "Zenmap nmap front end", ""},
	{"", "/search?q=%3Cmathematics", "Mozilla/5.0", ""},
	{"", "/search?q=%3Cobjects", "Mozilla/5.0", ""},
	{"", "/search?q=<objects", "Mozilla/5.0", ""},
	{"", "/search?q=%3Cembedded", "Mozilla/5.0", ""},
	{"", "/search?q=<embedded", "Mozilla/5.0", ""},
	{"", "/search?q=%3Cobject+of+desire%3E", "Mozilla/5.0", ""},
	{"", "/search?q=rock|cat+videos", "Mozilla/5.0", ""},
	{"", "/api?tags=foo|php+bar", "Mozilla/5.0", ""},
	{"", "/search?q=semi;id+card", "Mozilla/5.0", ""},
	{"", "/x?shell=/bin/zsh", "Mozilla/5.0", ""},
}

// requestFilterAllowedSamples are ordinary requests that must pass. They include separators inside list values and
// dotted names, which the rules must not read as probes.
var requestFilterAllowedSamples = []filterSample{
	{"", "/api/v1/items?filter=%7B%22name%22%3A%22o%27brien%22%7D", "Mozilla/5.0", ""}, {"", "/search?q=o'reilly+books", "", ""}, {"", "/files/report.v2.final.pdf", "", ""}, {"", "/files/my..file.txt", "", ""},
	{"", "/%E6%97%A5%E6%9C%AC/%E8%AA%9E", "", ""}, {"", "/caf%C3%A9/men%C3%BC", "", ""}, {"", "/wiki/Union_(set_theory)", "", ""}, {"", "/search?q=union+station+select+seats", "", ""}, {"", "/api?sort=-created_at&page=2", "", ""}, {"", "/.well-known/acme-challenge/abc", "", ""},
	{"", "/user/repo.git/info/refs?service=git-upload-pack", "git/2.43", ""}, {"", "/x;jsessionid=ABC123", "", ""}, {"", "/x;id=5", "", ""}, {"", "/a?b=1&c=2", "", ""}, {"", "/s?q=identity", "", ""}, {"", "/api/v1/logs?search=status:500", "", ""}, {"", "/socket.io/?EIO=4&transport=polling", "", ""},
	{"", "/app?onload=true", "", ""}, {"", "/s?q=a%26b", "", ""}, {"", "/img/catalog.png", "", ""}, {"", "/s?q=email@example.com", "", ""}, {"", "/graph?q=sum(rate(x[5m]))+by+(job)", "", ""}, {"", "/s?q=%22hello%20world%22", "", ""}, {"", "/s?q=1-2", "", ""}, {"", "/f?n=a%2000", "", ""},
	{"", "/api?fields=name|id|email", "", ""}, {"", "/api?fields=name%7Cid%7Cemail", "", ""}, {"", "/api?tags=java;php;python", "", ""}, {"", "/api?tags=java%3Bphp%3Bpython&x=1", "", ""}, {"", "/?price=$5", "", ""}, {"", "/?tpl={name}", "", ""}, {"", "/.github/x", "", ""}, {"", "/environment", "", ""},
	{"PROPFIND", "/remote.php/dav/files/u/a.b.c", "", ""}, {"", "/?redirect=%2Fdashboard", "", ""}, {"", "/d/x?var-x=All&from=now-6h", "", ""}, {"", "/cb?state=abc+/def==&code=Zm9v/YmFy+", "", ""}, {"", "/", "Uptime-Kuma/1.23", ""}, {"", "/", "curl/8.5", "https://example.com/a?b=c"}, {"", "/", "Go-http-client/1.1", ""},
	{"", "/a/b/c/d/.git/x", "", ""}, {"", "/api/media?path=/a/b&sort=name|asc", "", ""}, {"", "/s?q=select+a+union", "", ""}, {"", "/s?q=online+shop", "", ""}, {"", "/s?q=cmd+line", "", ""}, {"", "/s?q=a(b)c", "", ""}, {"", "/s?q=100%25+cotton", "", ""},
	{"", "/api/status", "", ""}, {"", "/static/js/app.3f9a1c.chunk.js", "Mozilla/5.0 (X11; Linux x86_64; rv:120.0) Gecko/20100101 Firefox/120.0", "https://example.test/"},
}

// resolveFilterPlaceholders resolves the request placeholders the way Caddy defines them: the raw request target, the
// decoded path (not cleaned), the raw query, the method, and header values.
func resolveFilterPlaceholders(s filterSample) map[string]string {
	method := s.method
	if method == "" {
		method = http.MethodGet
	}
	raw := method + " " + s.target + " HTTP/1.1\r\nHost: filter.example.test\r\nUser-Agent: " + s.ua + "\r\nReferer: " + s.ref + "\r\n\r\n"
	req, err := http.ReadRequest(bufio.NewReader(strings.NewReader(raw)))
	if err != nil {
		panic(fmt.Sprintf("corpus request %q does not parse: %v", s.target, err))
	}
	return map[string]string{
		placeholderURI:    req.RequestURI,
		placeholderPath:   req.URL.Path,
		placeholderQuery:  req.URL.RawQuery,
		placeholderMethod: req.Method,
		placeholderUA:     req.Header.Get("User-Agent"),
		placeholderRef:    req.Header.Get("Referer"),
	}
}

type compiledFilterSet struct {
	placeholder string
	re          *regexp.Regexp
}

type compiledFilterRule struct {
	category string
	sets     []compiledFilterSet
}

// compiledRequestFilter compiles every set once, as Caddy does at provision time.
var compiledRequestFilter = sync.OnceValue(func() []compiledFilterRule {
	out := make([]compiledFilterRule, 0, len(requestFilterRules))
	for _, rule := range requestFilterRules {
		compiled := compiledFilterRule{category: rule.Category}
		for _, set := range rule.Sets {
			compiled.sets = append(compiled.sets, compiledFilterSet{placeholder: set.Placeholder, re: regexp.MustCompile(set.Pattern)})
		}
		out = append(out, compiled)
	}
	return out
})

// firstFilterCategory returns the first category whose set matches, in evaluation order, or "" when none matches.
func firstFilterCategory(values map[string]string) string {
	for _, rule := range compiledRequestFilter() {
		for _, set := range rule.sets {
			if set.re.MatchString(values[set.placeholder]) {
				return rule.category
			}
		}
	}
	return ""
}

// filterProbe describes the sample as the caddymatchtest model sees a request.
func filterProbe(s filterSample) caddymatchtest.Probe {
	header := http.Header{}
	header.Set("User-Agent", s.ua)
	header.Set("Referer", s.ref)
	method := s.method
	if method == "" {
		method = http.MethodGet
	}
	return caddymatchtest.Probe{
		Addr: netip.MustParseAddr("198.51.100.7"),
		Request: &caddymatchtest.ProbeRequest{
			Method:     method,
			RequestURI: s.target,
			Header:     header,
		},
	}
}

// handlerJSON marshals one generated handler, which is what the caddymatchtest model reads.
func handlerJSON(t *testing.T, h Handler) []byte {
	t.Helper()
	raw, err := json.Marshal(h)
	require.NoError(t, err)
	return raw
}

// maxRepeatCount returns the largest counted repetition in a parsed pattern.
func maxRepeatCount(re *syntax.Regexp) int {
	most := 0
	if re.Op == syntax.OpRepeat && re.Max > most {
		most = re.Max
	}
	for _, sub := range re.Sub {
		most = max(most, maxRepeatCount(sub))
	}
	return most
}

func TestRequestFilterPatternsCompile(t *testing.T) {
	for _, rule := range requestFilterRules {
		for _, set := range rule.Sets {
			t.Run(rule.Category+" "+set.Placeholder, func(t *testing.T) {
				re, err := regexp.Compile(set.Pattern)
				require.NoError(t, err)
				assert.False(t, re.MatchString(""), "a pattern must not match an empty value")
				assert.Equal(t, 0, re.NumSubexp(), "patterns are capture-free")

				parsed, err := syntax.Parse(set.Pattern, syntax.Perl)
				require.NoError(t, err)
				assert.LessOrEqual(t, maxRepeatCount(parsed), 1000, "counted repetition stays at or below the RE2 cap")
			})
		}
	}
}

func TestRequestFilterCategoriesFollowRules(t *testing.T) {
	categories := RequestFilterCategories()
	require.Len(t, categories, len(requestFilterRules))
	assert.Equal(t, "method", categories[0])
	assert.Equal(t, "script_pattern", categories[len(categories)-1])
	seen := make(map[string]bool, len(categories))
	for _, c := range categories {
		assert.False(t, seen[c], "category %s is listed twice", c)
		seen[c] = true
	}

	known := []string{placeholderURI, placeholderPath, placeholderQuery, placeholderMethod, placeholderUA, placeholderRef}
	for _, rule := range requestFilterRules {
		for _, set := range rule.Sets {
			assert.Contains(t, known, set.Placeholder, "rule %s reads a request placeholder", rule.Category)
		}
	}
}

func TestRequestFilterBlockedSamplesAreRefused(t *testing.T) {
	for _, s := range requestFilterBlockedSamples {
		t.Run(s.name(), func(t *testing.T) {
			assert.NotEmpty(t, firstFilterCategory(resolveFilterPlaceholders(s)))
		})
	}
}

func TestRequestFilterFalsePositivesStayRefused(t *testing.T) {
	for _, s := range requestFilterFalsePositiveSamples {
		t.Run(s.name(), func(t *testing.T) {
			assert.NotEmpty(t, firstFilterCategory(resolveFilterPlaceholders(s)))
		})
	}
}

func TestRequestFilterAllowedSamplesPass(t *testing.T) {
	for _, s := range requestFilterAllowedSamples {
		t.Run(s.name(), func(t *testing.T) {
			assert.Empty(t, firstFilterCategory(resolveFilterPlaceholders(s)))
		})
	}
}

func TestRequestFilterBlockModeRefusesThroughModel(t *testing.T) {
	block := handlerJSON(t, requestFilterHandler(filterModeBlock))
	for _, s := range requestFilterBlockedSamples {
		t.Run("blocked "+s.name(), func(t *testing.T) {
			assert.True(t, caddymatchtest.HandlerRefuses(t, block, filterProbe(s)))
		})
	}
	for _, s := range requestFilterAllowedSamples {
		t.Run("allowed "+s.name(), func(t *testing.T) {
			assert.False(t, caddymatchtest.HandlerRefuses(t, block, filterProbe(s)))
		})
	}
}

func TestRequestFilterMonitorModeNeverRefuses(t *testing.T) {
	monitor := handlerJSON(t, requestFilterHandler(filterModeMonitor))
	for _, s := range requestFilterBlockedSamples {
		t.Run(s.name(), func(t *testing.T) {
			assert.False(t, caddymatchtest.HandlerRefuses(t, monitor, filterProbe(s)))
		})
	}
}

func TestRequestFilterHandlerShape(t *testing.T) {
	block := requestFilterHandler(filterModeBlock)
	require.Equal(t, "subroute", block["handler"])
	routes, ok := block["routes"].([]map[string]any)
	require.True(t, ok)
	require.Len(t, routes, len(requestFilterRules))

	for i, route := range routes {
		assert.Equal(t, requestFilterRules[i].Category, route["handle"].([]map[string]any)[0]["value"])
		assert.Equal(t, true, route["terminal"])
		assert.NotContains(t, route, "group", "block routes carry no group")

		matches := route["match"].([]map[string]any)
		require.Len(t, matches, len(requestFilterRules[i].Sets))
		for j, match := range matches {
			require.Len(t, match, 1, "each matcher set is one vars_regexp object")
			vars := match["vars_regexp"].(map[string]any)
			require.Len(t, vars, 1)
			fields := vars[requestFilterRules[i].Sets[j].Placeholder].(map[string]any)
			assert.Equal(t, map[string]any{"pattern": requestFilterRules[i].Sets[j].Pattern}, fields, "only pattern is set")
		}

		handle := route["handle"].([]map[string]any)
		require.Len(t, handle, 3)
		assert.Equal(t, map[string]any{"handler": "log_append", "key": filterRuleLogKey, "value": requestFilterRules[i].Category}, handle[0])
		assert.Equal(t, map[string]any{"handler": "log_append", "key": filterActionLogKey, "value": filterActionBlock}, handle[1])
		assert.Equal(t, "static_response", handle[2]["handler"])
		assert.Equal(t, 403, handle[2]["status_code"])
		assert.Equal(t, filterDenyBody, handle[2]["body"])
	}
}

func TestRequestFilterMonitorHandlerShape(t *testing.T) {
	monitor := requestFilterHandler(filterModeMonitor)
	routes := monitor["routes"].([]map[string]any)
	require.Len(t, routes, len(requestFilterRules))
	for i, route := range routes {
		assert.Equal(t, filterMonitorGroup, route["group"])
		assert.NotContains(t, route, "terminal", "monitor routes are not terminal")

		handle := route["handle"].([]map[string]any)
		require.Len(t, handle, 2, "monitor routes carry only the two log fields")
		assert.Equal(t, requestFilterRules[i].Category, handle[0]["value"])
		assert.Equal(t, filterActionMonitor, handle[1]["value"])
	}
	assert.NotContains(t, string(handlerJSON(t, monitor)), "static_response", "monitor never answers")
}

func TestRequestFilterHandlersSetNoVars(t *testing.T) {
	// log_append prefers a vars key of the same name, so no generated vars handler may use a category, block or monitor
	// as a key. The filter handlers themselves carry no vars handler.
	reserved := map[string]bool{filterActionBlock: true, filterActionMonitor: true}
	for _, category := range RequestFilterCategories() {
		reserved[category] = true
	}
	for _, h := range []Handler{requestFilterHandler(filterModeBlock), requestFilterHandler(filterModeMonitor)} {
		assert.NotContains(t, string(handlerJSON(t, h)), `"handler":"vars"`)
	}

	cfg := generateStagedConfig(t,
		models.ProxyHost{UUID: "novars-block", DomainNames: "novars-block.example.com", ForwardHost: "10.0.0.70", ForwardPort: 8080,
			Enabled: true, BlockExploits: true, Locations: []models.Location{{Path: "/x", ForwardHost: "10.0.0.71", ForwardPort: 9000}}},
		models.ProxyHost{UUID: "novars-monitor", DomainNames: "novars-monitor.example.com", ForwardHost: "10.0.0.72", ForwardPort: 8080,
			Enabled: true, BlockExploits: true, BlockExploitsMonitor: true},
	)
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	var doc any
	require.NoError(t, json.Unmarshal(raw, &doc))

	var walk func(v any)
	walk = func(v any) {
		switch node := v.(type) {
		case map[string]any:
			if node["handler"] == "vars" {
				for key := range node {
					if key != "handler" {
						assert.False(t, reserved[key], "a generated vars handler must not use the reserved key %q", key)
					}
				}
			}
			for _, child := range node {
				walk(child)
			}
		case []any:
			for _, child := range node {
				walk(child)
			}
		}
	}
	walk(doc)
}

func TestRequestFilterOffEmitsNothing(t *testing.T) {
	assert.Nil(t, requestFilterHandler(filterModeOff))
}

func TestRequestFilterModeFromFlags(t *testing.T) {
	cases := []struct {
		name    string
		block   bool
		monitor bool
		want    filterMode
	}{
		{name: "off", block: false, monitor: false, want: filterModeOff},
		{name: "off ignores the monitor flag", block: false, monitor: true, want: filterModeOff},
		{name: "block", block: true, monitor: false, want: filterModeBlock},
		{name: "monitor", block: true, monitor: true, want: filterModeMonitor},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			host := models.ProxyHost{BlockExploits: tc.block, BlockExploitsMonitor: tc.monitor}
			assert.Equal(t, tc.want, requestFilterMode(&host))
		})
	}
}

// requestFilterSink keeps the benchmark results live, so the compiler cannot drop the matching work.
var requestFilterSink int

// matchesAllRequestFilterSets evaluates every set with FindStringSubmatch, the call Caddy makes for each vars_regexp
// matcher. The count is returned so the work is not optimized away.
func matchesAllRequestFilterSets(compiled []compiledFilterRule, values map[string]string) int {
	hits := 0
	for _, rule := range compiled {
		for _, set := range rule.sets {
			if set.re.FindStringSubmatch(values[set.placeholder]) != nil {
				hits++
			}
		}
	}
	return hits
}

// requestFilterBenchSamples are the two request shapes the cost gate measures.
var requestFilterBenchSamples = []struct {
	name   string
	sample filterSample
}{
	{"asset", filterSample{"", "/static/js/app.3f9a1c.chunk.js", "Mozilla/5.0 (X11; Linux x86_64; rv:120.0) Gecko/20100101 Firefox/120.0", "https://example.test/"}},
	{"query", filterSample{"", requestFilterBenchQueryTarget, "Mozilla/5.0 (X11; Linux x86_64; rv:120.0) Gecko/20100101 Firefox/120.0", "https://example.test/"}},
}

// requestFilterBenchQueryTarget is a 185-byte path with a repeated JSON-like query.
var requestFilterBenchQueryTarget = strings.Repeat("/api/v1/items?filter=%7B%22name%22%3A%22abc%22%7D&page=2&", 4)[:185]

func BenchmarkRequestFilter(b *testing.B) {
	compiled := compiledRequestFilter()
	for _, bench := range requestFilterBenchSamples {
		values := resolveFilterPlaceholders(bench.sample)
		b.Run(bench.name, func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				requestFilterSink = matchesAllRequestFilterSets(compiled, values)
			}
		})
	}
}
