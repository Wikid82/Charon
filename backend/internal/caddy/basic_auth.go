package caddy

import "slices"

// requestHeaderRemoval returns a handler that deletes the named request headers before the next handler runs. The
// names are copied, so the caller's slice can change afterwards without affecting the handler.
func requestHeaderRemoval(names ...string) Handler {
	return Handler{
		"handler": "headers",
		"request": map[string]any{"delete": slices.Clone(names)},
	}
}
