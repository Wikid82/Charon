package handlers

import (
	"fmt"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/Wikid82/charon/backend/internal/api/middleware"
	"github.com/Wikid82/charon/backend/internal/caddy"
	"github.com/Wikid82/charon/backend/internal/services"
	"github.com/Wikid82/charon/backend/internal/util"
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

	existingHosts, ok := listExistingHostsForImport(c, svc)
	if !ok {
		return importCommitResult{}, false
	}

	for _, host := range proxyHosts {
		action := resolutions[host.DomainNames]
		customName := names[host.DomainNames]

		// "keep" means keep existing (don't import), same as "skip"
		if action == "skip" || action == "keep" {
			res.Skipped++
			continue
		}

		// Handle overwrite: the stored host keeps its settings; the import changes only what ImportedHostUpdate carries
		if action == "overwrite" {
			if existing, found := findOverlappingHost(existingHosts, host.DomainNames); found {
				upd := services.ImportedHostUpdate{
					Name:             customName,
					ForwardScheme:    host.ForwardScheme,
					ForwardHost:      host.ForwardHost,
					ForwardPort:      host.ForwardPort,
					SSLForced:        host.SSLForced,
					WebsocketSupport: host.WebsocketSupport,
					BasicAuth:        importedBasicAuth(host.BasicAuthEnabled, host.BasicAuthUsername, host.BasicAuthPasswordHash),
				}
				if err := svc.OverwriteImported(budget, existing.ID, upd); err != nil {
					errMsg := fmt.Sprintf("%s: %s", host.DomainNames, importErrorText(err))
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

		// Create new host
		if customName != "" {
			host.Name = customName
		}
		if action == "rename" {
			host.DomainNames += "-imported"
		}
		host.UUID = uuid.NewString()
		if err := svc.CreateImported(budget, &host); err != nil {
			errMsg := fmt.Sprintf("%s: %s", host.DomainNames, importErrorText(err))
			res.Errors = append(res.Errors, errMsg)
			middleware.GetRequestLogger(c).WithField("host", util.SanitizeForLog(host.DomainNames)).WithField("error", util.SanitizeForLog(errMsg)).Error("Import Commit Error")
		} else {
			res.Created++
			middleware.GetRequestLogger(c).WithField("host", util.SanitizeForLog(host.DomainNames)).Info("Import Commit Success: Created host")
		}
	}

	return res, true
}

// importedBasicAuth is the password prompt an import carries, or nil when the file has none.
func importedBasicAuth(enabled bool, username, passwordHash string) *services.ImportedBasicAuth {
	if !enabled {
		return nil
	}
	return &services.ImportedBasicAuth{Username: username, PasswordHash: passwordHash}
}
