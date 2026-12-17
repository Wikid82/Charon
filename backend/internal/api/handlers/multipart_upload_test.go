package handlers

import (
	"bytes"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/api/middleware"
)

const (
	testUploadField = "icon"
	testLimit       = 512 << 10 // 512 KiB; the helper itself is source-agnostic
)

// uploadOutcome is what the test handler got back from readMultipartFile.
type uploadOutcome struct {
	data []byte
	err  error
}

// multipartFileRequest builds a POST with one file part named field holding content.
func multipartFileRequest(t *testing.T, field string, content []byte) *http.Request {
	t.Helper()
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile(field, "file.bin")
	require.NoError(t, err)
	_, err = part.Write(content)
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	req := httptest.NewRequest(http.MethodPost, "/upload", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	return req
}

// readOnlyEngine serves an upload that calls readMultipartFile for testUploadField with testLimit and stores the
// result in out. It installs middleware.RequestID(), as BaseChain does, so the request copy it makes is exercised.
func readOnlyEngine(limit int64, out *uploadOutcome) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.RequestID())
	r.POST("/upload", func(c *gin.Context) {
		out.data, out.err = readMultipartFile(c, testUploadField, limit)
		c.Status(http.StatusOK)
	})
	return r
}

// serveUpload posts content as the upload field and returns what readMultipartFile produced.
func serveUpload(t *testing.T, content []byte) uploadOutcome {
	t.Helper()
	var out uploadOutcome
	r := readOnlyEngine(testLimit, &out)
	r.ServeHTTP(httptest.NewRecorder(), multipartFileRequest(t, testUploadField, content))
	return out
}

func TestReadMultipartFile_ExactLimitAccepted(t *testing.T) {
	content := bytes.Repeat([]byte{'a'}, testLimit)
	out := serveUpload(t, content)
	require.NoError(t, out.err)
	assert.Equal(t, content, out.data)
}

func TestReadMultipartFile_OneByteOverLimitRejected(t *testing.T) {
	out := serveUpload(t, bytes.Repeat([]byte{'a'}, testLimit+1))
	assert.ErrorIs(t, out.err, ErrFileTooLarge, "the file's own bytes are checked against the limit")
}

func TestReadMultipartFile_BodyOverHeadroomRejected(t *testing.T) {
	out := serveUpload(t, bytes.Repeat([]byte{'a'}, testLimit+multipartHeadroom+1024))
	assert.ErrorIs(t, out.err, ErrFileTooLarge, "the body cap maps to ErrFileTooLarge")
}

func TestReadMultipartFile_MissingFieldReturnsErrMissingFileField(t *testing.T) {
	var out uploadOutcome
	r := readOnlyEngine(testLimit, &out)
	// The part is named "other", so the requested field is absent.
	r.ServeHTTP(httptest.NewRecorder(), multipartFileRequest(t, "other", []byte("x")))

	assert.ErrorIs(t, out.err, errMissingFileField)
}

func TestReadMultipartFile_EmptyFileRejected(t *testing.T) {
	out := serveUpload(t, []byte{})
	assert.ErrorIs(t, out.err, errEmptyFile)
}

func TestReadMultipartFile_NotMultipartIsAParseError(t *testing.T) {
	var out uploadOutcome
	r := readOnlyEngine(testLimit, &out)
	req := httptest.NewRequest(http.MethodPost, "/upload", strings.NewReader("plain body"))
	req.Header.Set("Content-Type", "text/plain")
	r.ServeHTTP(httptest.NewRecorder(), req)

	require.Error(t, out.err)
	assert.False(t, errors.Is(out.err, ErrFileTooLarge))
	assert.Nil(t, out.data)
}

// TestReadMultipartFile_RemovesSpilledTempFiles: a file part above the in-memory threshold is written to a temp file
// while the form is parsed. Through a RequestID-wrapped router the form is only cleaned up by readMultipartFile, so
// the temp directory must be empty once the handler returns.
func TestReadMultipartFile_RemovesSpilledTempFiles(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)

	// Just over the limit: the part spills to disk during parsing, then the size check rejects it.
	out := serveUpload(t, bytes.Repeat([]byte{'c'}, testLimit+1))
	require.ErrorIs(t, out.err, ErrFileTooLarge)

	entries, readErr := os.ReadDir(tmp)
	require.NoError(t, readErr)
	assert.Empty(t, entries, "no multipart temp file may survive the request")
}

func TestReadMultipartFile_RemovesSpilledTempFilesOnSuccess(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)

	content := bytes.Repeat([]byte{'d'}, testLimit)
	out := serveUpload(t, content)
	require.NoError(t, out.err)
	assert.Equal(t, content, out.data)

	entries, readErr := os.ReadDir(tmp)
	require.NoError(t, readErr)
	assert.Empty(t, entries)
}

func TestIsMaxBytesError(t *testing.T) {
	assert.True(t, isMaxBytesError(&http.MaxBytesError{Limit: 1}))
	assert.True(t, isMaxBytesError(errors.Join(errors.New("outer"), &http.MaxBytesError{Limit: 1})))
	assert.False(t, isMaxBytesError(errors.New("other")))
}
