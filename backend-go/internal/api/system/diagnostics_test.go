package system

import (
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestMemoryDiagnostics_ReportsMemoryWithoutSessionManager(t *testing.T) {
	router := gin.New()
	router.GET("/memory", MemoryDiagnostics(nil))
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/memory", nil))
	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, "no-store", recorder.Header().Get("Cache-Control"))
	var result struct {
		GoMemory struct {
			HeapAlloc uint64 `json:"heap_alloc_bytes"`
			HeapInuse uint64 `json:"heap_inuse_bytes"`
		} `json:"go_memory"`
		ResponsesCache struct {
			Sessions int `json:"sessions"`
		} `json:"responses_cache"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &result))
	require.Positive(t, result.GoMemory.HeapAlloc)
	require.GreaterOrEqual(t, result.GoMemory.HeapInuse, result.GoMemory.HeapAlloc)
	require.Zero(t, result.ResponsesCache.Sessions)
}

func TestHeapDiagnostics_ExportsCompressedProfileAndRejectsInvalidGC(t *testing.T) {
	router := gin.New()
	router.GET("/heap", HeapDiagnostics())
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/heap?gc=0", nil))
	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, "no-store", recorder.Header().Get("Cache-Control"))
	require.Equal(t, `attachment; filename="heap.pprof"`, recorder.Header().Get("Content-Disposition"))
	reader, err := gzip.NewReader(recorder.Body)
	require.NoError(t, err)
	profile, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	require.NotEmpty(t, profile)

	recorder = httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/heap?gc=invalid", nil))
	require.Equal(t, http.StatusBadRequest, recorder.Code)
	require.Contains(t, recorder.Body.String(), "gc 只接受 0 或 1")
}
