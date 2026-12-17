package caddy

import (
	"encoding/json"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"

	"github.com/styxworks/charon/backend/internal/logger"
)

// Validate performs pre-flight validation on a Caddy config before applying it.
func Validate(cfg *Config) error {
	if cfg == nil {
		return fmt.Errorf("config cannot be nil")
	}

	if cfg.Apps.HTTP == nil {
		return nil // Empty config is valid
	}

	// Track seen host+path matchers (see matcherKey) across all servers
	seenMatchers := make(map[string]struct{})

	for serverName, server := range cfg.Apps.HTTP.Servers {
		if len(server.Listen) == 0 {
			return fmt.Errorf("server %s has no listen addresses", serverName)
		}

		// Validate listen addresses
		for _, addr := range server.Listen {
			if err := validateListenAddr(addr); err != nil {
				return fmt.Errorf("invalid listen address %s in server %s: %w", addr, serverName, err)
			}
		}

		// Catch-all hosts are tracked per server: routes only shadow each other within one server
		catchAllHosts := make(map[string]struct{})

		// Validate routes
		for i, route := range server.Routes {
			if err := validateRoute(route, seenMatchers, catchAllHosts); err != nil {
				return fmt.Errorf("invalid route %d in server %s: %w", i, serverName, err)
			}
		}
	}

	// Validate JSON marshalling works
	if _, err := jsonMarshalValidate(cfg); err != nil {
		return fmt.Errorf("config cannot be marshalled to JSON: %w", err)
	}

	return nil
}

// allow tests to override JSON marshalling to simulate errors
var jsonMarshalValidate = json.Marshal

func validateListenAddr(addr string) error {
	// Strip network type prefix if present (tcp/, udp/)
	if idx := strings.Index(addr, "/"); idx != -1 {
		addr = addr[idx+1:]
	}

	// Parse host:port
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid address format: %w", err)
	}

	// Validate port
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return fmt.Errorf("invalid port: %w", err)
	}
	if port < 1 || port > 65535 {
		return fmt.Errorf("port %d out of range (1-65535)", port)
	}

	// Validate host (allow empty for wildcard binding)
	if host != "" && net.ParseIP(host) == nil {
		return fmt.Errorf("invalid IP address: %s", host)
	}

	return nil
}

// matcherKey identifies a route matcher by its host and path restriction.
// Paths are case-folded and sorted, so order and case cannot hide a duplicate.
// A matcher without paths keys on the bare host.
func matcherKey(host string, paths []string) string {
	if len(paths) == 0 {
		return host
	}
	normalized := make([]string, len(paths))
	for i, p := range paths {
		normalized[i] = strings.ToLower(p)
	}
	sort.Strings(normalized)
	// NUL cannot appear in a hostname, so host and paths never collide
	return host + "\x00" + strings.Join(normalized, "\x00")
}

// validateRoute rejects a route whose host+path matcher was already seen, and
// a path route for a host whose catch-all (no-path) route came earlier in the
// same server. Distinct path sets on one host are allowed (several Locations,
// the emergency+main pattern, and recovery routes ahead of the main route).
func validateRoute(route *Route, seenMatchers, catchAllHosts map[string]struct{}) error {
	if len(route.Handle) == 0 {
		return fmt.Errorf("route has no handlers")
	}

	for _, match := range route.Match {
		for _, host := range match.Host {
			key := matcherKey(host, match.Path)
			if _, seen := seenMatchers[key]; seen {
				logger.Log().WithFields(map[string]any{
					"host":  host,
					"paths": match.Path,
				}).Error("[VALIDATOR] Duplicate route for host")
				return fmt.Errorf("duplicate route for host %s", host)
			}
			seenMatchers[key] = struct{}{}

			if len(match.Path) == 0 {
				catchAllHosts[host] = struct{}{}
				continue
			}
			if _, afterCatchAll := catchAllHosts[host]; afterCatchAll {
				logger.Log().WithField("host", host).Error("[VALIDATOR] Path route follows catch-all route")
				return fmt.Errorf("path route for host %s follows its catch-all route", host)
			}
		}
	}

	// Validate handlers
	for i, handler := range route.Handle {
		if err := validateHandler(handler); err != nil {
			return fmt.Errorf("invalid handler %d: %w", i, err)
		}
	}

	return nil
}

func validateHandler(handler Handler) error {
	handlerType, ok := handler["handler"].(string)
	if !ok {
		return fmt.Errorf("handler missing 'handler' field")
	}

	switch handlerType {
	case "reverse_proxy":
		return validateReverseProxy(handler)
	case "file_server", "static_response":
		return nil // Accept other common handlers
	default:
		// Unknown handlers are allowed (Caddy is extensible)
		return nil
	}
}

// validateReverseProxy accepts upstreams in the generated form ([]map[string]any)
// and in the decoded JSON form ([]any of objects), which is what a handler
// from advanced configuration holds after a JSON round trip.
func validateReverseProxy(handler Handler) error {
	switch upstreams := handler["upstreams"].(type) {
	case []map[string]any:
		if len(upstreams) == 0 {
			return fmt.Errorf("reverse_proxy has no upstreams")
		}
		for i, upstream := range upstreams {
			if err := validateUpstreamDial(i, upstream); err != nil {
				return err
			}
		}
		return nil
	case []any:
		if len(upstreams) == 0 {
			return fmt.Errorf("reverse_proxy has no upstreams")
		}
		for i, raw := range upstreams {
			upstream, ok := raw.(map[string]any)
			if !ok {
				return fmt.Errorf("upstream %d is not an object", i)
			}
			if err := validateUpstreamDial(i, upstream); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("reverse_proxy missing upstreams")
	}
}

func validateUpstreamDial(i int, upstream map[string]any) error {
	dial, ok := upstream["dial"].(string)
	if !ok || dial == "" {
		return fmt.Errorf("upstream %d missing dial address", i)
	}

	// Validate dial address format (host:port)
	if _, _, err := net.SplitHostPort(dial); err != nil {
		return fmt.Errorf("upstream %d has invalid dial address %s: %w", i, dial, err)
	}
	return nil
}
