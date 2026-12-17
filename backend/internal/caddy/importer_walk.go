package caddy

import (
	"encoding/json"
	"slices"
)

// Handler names the site walker distinguishes.
const (
	subrouteHandlerName     = "subroute"
	invokeHandlerName       = "invoke"
	reverseProxyHandlerName = "reverse_proxy"
	rewriteHandlerName      = "rewrite"
	fileServerHandlerName   = "file_server"

	// maxSiteDepth caps how deep subroutes are followed. A subroute at this depth is not read, and the site is opaque.
	maxSiteDepth = 32
)

// User-facing warnings about the parts of a site the importer could not use.
const (
	upstreamWarnScoped     = "Some requests to this site go to a different app; only the main app was imported."
	upstreamWarnOnlyScoped = "This site sends only some requests to an app, so it was not imported."
	warnRewrite            = "Rewrite rules not supported - manual configuration required"
	warnFileServer         = "File server directives not supported"
	warnUpstreamTLS        = "Upstream TLS options are not supported; the certificate is checked with the default settings"
)

// defaultForwardPort is the port of an upstream dial that names no valid port.
const defaultForwardPort = 80

// siteHandler is one handler of a site, with whether a route match limits it to some requests.
type siteHandler struct {
	handler *CaddyHandler
	scoped  bool
}

// siteScan is every handler of a site route, in document order and depth first, across all subroutes.
type siteScan struct {
	handlers []siteHandler
	// unreadable is set when a route could not be decoded or its route list has an unexpected type. Its handlers are
	// unknown, so no password prompt is mapped from the site.
	unreadable bool
	// opaque is set when part of the site is not read: an invoke handler (named routes are not parsed), a handle_response
	// or other route list, or a subroute past maxSiteDepth.
	opaque bool
}

// subrouteRoute is the part of a subroute route the walker reads. Subroute routes arrive as generic values, so the
// match list is kept raw: only its presence matters.
type subrouteRoute struct {
	Match  []json.RawMessage `json:"match"`
	Handle []*CaddyHandler   `json:"handle"`
}

// scanSite walks every route of a site, including nested subroutes, and records each handler with its scope.
func scanSite(handle []*CaddyHandler) siteScan {
	var scan siteScan
	scan.walk(handle, false, 0)
	return scan
}

func (s *siteScan) walk(handles []*CaddyHandler, scoped bool, depth int) {
	for _, handler := range handles {
		if handler == nil {
			continue
		}
		if handler.Handler == subrouteHandlerName {
			s.walkSubroute(handler, scoped, depth)
			continue
		}
		if handler.Handler == invokeHandlerName || handler.Routes != nil || handler.HandleResponse != nil {
			s.opaque = true
		}
		s.handlers = append(s.handlers, siteHandler{handler: handler, scoped: scoped})
	}
}

// walkSubroute reads every route of a subroute. A route inside a route with a matcher is scoped too.
func (s *siteScan) walkSubroute(handler *CaddyHandler, scoped bool, depth int) {
	if depth >= maxSiteDepth {
		s.opaque = true
		return
	}
	if handler.Routes == nil {
		return
	}
	routes, ok := handler.Routes.([]any)
	if !ok {
		s.unreadable = true
		return
	}
	for _, raw := range routes {
		route, ok := decodeSubrouteRoute(raw)
		if !ok {
			// An unreadable route might hold a prompt, so the site must not be mapped on partial evidence.
			s.unreadable = true
			continue
		}
		s.walk(route.Handle, scoped || len(route.Match) > 0, depth+1)
	}
}

// decodeSubrouteRoute reads one generic subroute route into its typed form. It reports false when the route does not
// have the expected shape.
func decodeSubrouteRoute(raw any) (subrouteRoute, bool) {
	var route subrouteRoute
	data, err := json.Marshal(raw)
	if err != nil || json.Unmarshal(data, &route) != nil {
		return subrouteRoute{}, false
	}
	return route, true
}

// basicAuthPrompts returns the authentication handlers found in the site.
func (s siteScan) basicAuthPrompts() []siteHandler {
	var prompts []siteHandler
	for _, sh := range s.handlers {
		if sh.handler.Handler == basicAuthHandler {
			prompts = append(prompts, sh)
		}
	}
	return prompts
}

// isUpstream reports whether a handler is the site's app proxy. A reverse_proxy with handle_response is not: it is the
// auth hop that forward_auth adapts to.
func isUpstream(handler *CaddyHandler) bool {
	return handler.Handler == reverseProxyHandlerName && handler.HandleResponse == nil
}

// pickUpstream chooses the site's app proxy: the first unscoped reverse_proxy that is not an auth hop (D4). A scoped
// proxy that points elsewhere is reported, and a site whose proxies are all scoped has no upstream to import.
func pickUpstream(scan siteScan) (upstream *CaddyHandler, warnings []string) {
	var scoped []*CaddyHandler
	for _, sh := range scan.handlers {
		if !isUpstream(sh.handler) {
			continue
		}
		if sh.scoped {
			scoped = append(scoped, sh.handler)
		} else if upstream == nil {
			upstream = sh.handler
		}
	}
	if upstream == nil {
		if len(scoped) > 0 {
			return nil, []string{upstreamWarnOnlyScoped}
		}
		return nil, nil
	}

	dial := upstreamDial(upstream)
	for _, handler := range scoped {
		if upstreamDial(handler) != dial {
			return upstream, []string{upstreamWarnScoped}
		}
	}
	return upstream, nil
}

// upstreamDial returns the address of a reverse_proxy's first upstream, or "" when it has none.
func upstreamDial(handler *CaddyHandler) string {
	upstreams, _ := handler.Upstreams.([]any)
	if len(upstreams) == 0 {
		return ""
	}
	upstream, _ := upstreams[0].(map[string]any)
	dial, _ := upstream["dial"].(string)
	return dial
}

// unsupportedFeatureWarnings returns the warnings for handlers Charon does not model. Each warning appears once.
func unsupportedFeatureWarnings(handlers []siteHandler) []string {
	var warnings []string
	for _, sh := range handlers {
		var warning string
		switch sh.handler.Handler {
		case rewriteHandlerName:
			warning = warnRewrite
		case fileServerHandlerName:
			warning = warnFileServer
		}
		if warning != "" && !slices.Contains(warnings, warning) {
			warnings = append(warnings, warning)
		}
	}
	return warnings
}
