package handlers

import (
	"fmt"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/caddy"
	"github.com/styxworks/charon/backend/internal/services"
	"github.com/styxworks/charon/backend/internal/util"
)

// importCommitResult summarizes one commit for the JSON response.
type importCommitResult struct {
	Created, Updated, Skipped int
	Errors                    []string
}

// commitImportedHosts writes parsed hosts with the user's resolutions (skip|keep|rename|overwrite) and names. It is
// the single commit loop for the Caddyfile, Charon JSON and NPM formats. ok=false means the existing host list could
// not be loaded; the 500 response is already written, so the caller must return without writing anything else.
func commitImportedHosts(c *gin.Context, svc ProxyHostServiceInterface, parsed []caddy.ParsedHost,
	resolutions, names map[string]string) (importCommitResult, bool) {
	budget := services.NewImportNameBudget()
	defer budget.Close()

	res := importCommitResult{Errors: []string{}}
	proxyHosts := caddy.ConvertToProxyHosts(parsed)
	promptNotImported := promptNotImportedByDomain(parsed)

	existingHosts, ok := listExistingHostsForImport(c, svc)
	if !ok {
		return importCommitResult{}, false
	}

	for _, imported := range proxyHosts {
		host := imported.Host
		action := resolutions[host.DomainNames]
		customName := names[host.DomainNames]
		notImported := promptNotImported[host.DomainNames]

		// "keep" means keep existing (don't import), same as "skip"
		if action == "skip" || action == "keep" {
			res.Skipped++
			continue
		}

		// Handle overwrite: the stored host keeps its settings; the import changes only what ImportedHostUpdate carries
		if action == "overwrite" {
			if existing, found := findOverlappingHost(existingHosts, host.DomainNames); found {
				upd := services.ImportedHostUpdate{
					Name:              customName,
					ForwardScheme:     host.ForwardScheme,
					ForwardHost:       host.ForwardHost,
					ForwardPort:       host.ForwardPort,
					SSLForced:         host.SSLForced,
					WebsocketSupport:  host.WebsocketSupport,
					BasicAuth:         importedBasicAuth(host.BasicAuthEnabled, host.BasicAuthUsername, host.BasicAuthPasswordHash),
					PromptNotImported: notImported,
				}
				if err := svc.OverwriteImported(budget, existing.ID, upd); err != nil {
					errMsg := fmt.Sprintf("%s: %s", host.DomainNames, hostWriteFailure(c, err))
					res.Errors = append(res.Errors, errMsg)
					middleware.GetRequestLogger(c).WithField("host", util.SanitizeForLog(host.DomainNames)).WithField("error", util.SanitizeForLog(errMsg)).Error("Import Commit Error (update)")
				} else {
					res.Updated++
					middleware.GetRequestLogger(c).WithField("host", util.SanitizeForLog(host.DomainNames)).Info("Import Commit Success: Updated host")
				}
				continue
			}
			// If "overwrite" but doesn't exist, fall through to create
		}

		// A rename whose name equals the overlapping host's stored name is the pre-filled default, not a choice. It is
		// not sent, so the renamed host keeps the default name instead of sharing one with the existing host.
		if action == "rename" && customName != "" {
			if existing, found := findOverlappingHost(existingHosts, host.DomainNames); found && customName == existing.Name {
				customName = ""
			}
		}

		// Create new host
		if customName != "" {
			host.Name = customName
		}
		if action == "rename" {
			host.DomainNames += "-imported"
		}
		host.UUID = uuid.NewString()
		// A host whose file prompt could not be imported is created switched off (D5). The sent key keeps the column
		// default from switching it back on.
		sentKeys := imported.SentKeys
		if notImported {
			host.Enabled = false
			sentKeys = append(sentKeys, "enabled")
		}
		if err := svc.CreateImported(budget, &host, sentKeys...); err != nil {
			errMsg := fmt.Sprintf("%s: %s", host.DomainNames, hostWriteFailure(c, err))
			res.Errors = append(res.Errors, errMsg)
			middleware.GetRequestLogger(c).WithField("host", util.SanitizeForLog(host.DomainNames)).WithField("error", util.SanitizeForLog(errMsg)).Error("Import Commit Error")
		} else {
			res.Created++
			middleware.GetRequestLogger(c).WithField("host", util.SanitizeForLog(host.DomainNames)).Info("Import Commit Success: Created host")
		}
	}

	return res, true
}

// promptNotImportedByDomain maps each parsed domain whose password prompt was found but not imported (D5).
func promptNotImportedByDomain(parsed []caddy.ParsedHost) map[string]bool {
	out := make(map[string]bool)
	for _, host := range parsed {
		if host.PromptNotImported {
			out[host.DomainNames] = true
		}
	}
	return out
}

// importedBasicAuth is the password prompt an import carries, or nil when the file has none.
func importedBasicAuth(enabled bool, username, passwordHash string) *services.ImportedBasicAuth {
	if !enabled {
		return nil
	}
	return &services.ImportedBasicAuth{Username: username, PasswordHash: passwordHash}
}
