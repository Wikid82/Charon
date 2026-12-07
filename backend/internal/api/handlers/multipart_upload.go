package handlers

import (
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
)

// multipartHeadroom is the room allowed on top of a file's own limit for multipart boundaries and part headers, so
// framing never eats into the file's size limit.
const multipartHeadroom = 64 << 10

var (
	// ErrFileTooLarge reports a file (or a request body) over the limit. Callers answer 413.
	ErrFileTooLarge = errors.New("file too large")
	// errMissingFileField reports that the request has no file part under the requested field name. Callers answer 400.
	errMissingFileField = errors.New("missing file field")
	// errEmptyFile reports a file part with no bytes. Callers answer 400.
	errEmptyFile = errors.New("file is empty")
)

// readMultipartFile reads one file field of at most maxBytes from a multipart request. The body is capped at maxBytes
// plus multipartHeadroom, and the file's own bytes are checked against maxBytes. Temporary files that the form parser
// writes to disk are removed on every path.
func readMultipartFile(c *gin.Context, field string, maxBytes int64) ([]byte, error) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes+multipartHeadroom)

	// The cleanup is required, not defensive. middleware.RequestID() replaces c.Request with a shallow copy, so
	// net/http's own cleanup never sees the form this parse creates. The deferred RemoveAll is the only cleanup. It is
	// registered before parsing so that a failed parse is covered too.
	defer func() {
		if form := c.Request.MultipartForm; form != nil {
			_ = form.RemoveAll()
		}
	}()

	if err := c.Request.ParseMultipartForm(maxBytes); err != nil {
		if isMaxBytesError(err) {
			return nil, ErrFileTooLarge
		}
		return nil, fmt.Errorf("parse multipart form: %w", err)
	}

	file, _, err := c.Request.FormFile(field)
	if err != nil {
		if errors.Is(err, http.ErrMissingFile) {
			return nil, errMissingFileField
		}
		return nil, fmt.Errorf("open %s field: %w", field, err)
	}
	defer func() { _ = file.Close() }()

	// Read one byte past the limit, so an oversized file is detected here.
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read %s field: %w", field, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrFileTooLarge
	}
	if len(data) == 0 {
		return nil, errEmptyFile
	}
	return data, nil
}

// isMaxBytesError reports whether err comes from the request body cap.
func isMaxBytesError(err error) bool {
	var maxErr *http.MaxBytesError
	return errors.As(err, &maxErr)
}
