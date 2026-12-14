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

		// Apply custom name from user input
		if customName, ok := names[host.DomainNames]; ok && customName != "" {
			host.Name = customName
		}

		// "keep" means keep existing (don't import), same as "skip"
		if action == "skip" || action == "keep" {
			res.Skipped++
			continue
		}

		if action == "rename" {
			host.DomainNames += "-imported"
		}

		// Handle overwrite: preserve existing ID, UUID, and certificate
		if action == "overwrite" {
			if existing, found := findOverlappingHost(existingHosts, host.DomainNames); found {
				host.ID = existing.ID
				host.UUID = existing.UUID
				host.CertificateID = existing.CertificateID // Preserve certificate association
				host.CreatedAt = existing.CreatedAt

				if err := svc.UpdateImported(budget, &host); err != nil {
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
