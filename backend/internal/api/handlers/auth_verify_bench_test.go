package handlers

import (
	"net/http"
	"testing"

	"github.com/styxworks/charon/backend/internal/models"
)

// BenchmarkVerify measures one allowed gateway check. The cached case reuses the decision cache; the uncached case
// invalidates it before every request, so each check pays the full user and host lookups.
func BenchmarkVerify(b *testing.B) {
	g := newGatewayFixture(b)
	protected := seedForwardAuthHost(b, g.db, "app.example.com", true)
	user := seedForwardAuthUser(b, g.db, models.PermissionModeDenyAll, protected)
	cookie := forwardCookie(mustForwardToken(b, g.handler, user))
	headers := g.hopHeaders(map[string]string{"X-Forwarded-Host": "app.example.com"})
	request := gatewayRequest{method: http.MethodGet, peer: testLoopbackPeer, headers: headers, cookies: []*http.Cookie{cookie}}

	check := func(b *testing.B) {
		b.Helper()
		if w := g.send(request); w.Code != http.StatusOK {
			b.Fatalf("verify returned %d, want 200", w.Code)
		}
	}

	b.Run("cached", func(b *testing.B) {
		check(b)
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			check(b)
		}
	})
	b.Run("uncached", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			g.handler.decisions.invalidate()
			check(b)
		}
	})
}
