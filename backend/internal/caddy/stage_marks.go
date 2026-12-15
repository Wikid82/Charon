package caddy

// accessLogStageKey is the access log field that records which part of a proxy host route answered the request.
const accessLogStageKey = "charon_stage"

// Stage values written to accessLogStageKey. Each names the handler group that answered a request.
const (
	stageDecision      = "address_block"
	stageCrowdSec      = "crowdsec"
	stageWAF           = "waf"
	stageRateLimit     = "rate_limit"
	stageAccessList    = "access_list"
	stageRequestFilter = "request_filter" // per-host request filter; answers 403 only in Block mode
	stageBasicAuth     = "basic_auth"     // per-host password prompt; a 401 here is a challenge, not a block
	stageForwardAuth   = "forward_auth"   // sign-in gateway check against Charon's verify endpoint
	stageCustom        = "custom"         // handlers from the host's advanced configuration, other than "waf"
	stageUpstream      = "upstream"       // the reverse proxy; anything answered here comes from the upstream
)

// stageLogHandler appends the stage variable to the access log entry. It is the first handler of every proxy host route.
func stageLogHandler() Handler {
	return Handler{
		"handler": "log_append",
		"key":     accessLogStageKey,
		"value":   accessLogStageKey,
	}
}

// stageMark sets the stage variable, so the access log entry records the stage that follows it.
func stageMark(stage string) Handler {
	return Handler{
		"handler":         "vars",
		accessLogStageKey: stage,
	}
}

// appendStaged appends a stage mark and then h. A nil handler is skipped, so a security handler that was not built
// leaves no mark behind.
func appendStaged(list []Handler, stage string, h Handler) []Handler {
	if h == nil {
		return list
	}
	return append(list, stageMark(stage), h)
}

// advancedHandlerStage returns the stage for a handler from the host's advanced configuration.
func advancedHandlerStage(h Handler) string {
	if name, _ := h["handler"].(string); name == "waf" {
		return stageWAF
	}
	return stageCustom
}

// appendAdvancedHandler appends an advanced configuration handler, marked with its stage.
func appendAdvancedHandler(list []Handler, h Handler) []Handler {
	return appendStaged(list, advancedHandlerStage(h), h)
}
