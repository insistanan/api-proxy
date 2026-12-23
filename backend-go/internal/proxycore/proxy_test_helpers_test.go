package proxycore

import (
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/storage/logger"
)

func runConfiguredAttempt(t *testing.T, attempt UpstreamAttempt) UpstreamAttemptResult {
	t.Helper()
	if attempt.ConfigManager != nil && attempt.Upstream != nil && len(attempt.Upstream.APIKeys) > 0 &&
		attempt.Context != nil && attempt.Context.Request != nil && attempt.Context.Request.Context().Err() == nil {
		added, err := attempt.ConfigManager.AddChannel("messages", *attempt.Upstream)
		require.NoError(t, err)
		channels, _, err := attempt.ConfigManager.GetChannelConfig("messages")
		require.NoError(t, err)
		*attempt.Upstream = channels[added.Index]
	}
	return attempt.TryWithModelMappingFailover()
}

func registerHealthUpstream(t *testing.T, cfgManager *config.ConfigManager, upstream *config.UpstreamConfig) {
	t.Helper()
	added, err := cfgManager.AddChannel("messages", *upstream)
	require.NoError(t, err)
	channels, _, err := cfgManager.GetChannelConfig("messages")
	require.NoError(t, err)
	*upstream = channels[added.Index]
}

type recordingServer struct {
	server  *httptest.Server
	mu      sync.Mutex
	bodies  []string
	headers []http.Header
}

func newRecordingServer(t *testing.T, respond func(seq int, r *http.Request, body string) (int, string)) *recordingServer {
	t.Helper()
	return newRecordingServerWithRetryAfter(t, "0", respond)
}

func newRecordingServerWithRetryAfter(t *testing.T, retryAfter string, respond func(int, *http.Request, string) (int, string)) *recordingServer {
	t.Helper()
	rs := &recordingServer{}
	rs.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		rs.mu.Lock()
		seq := len(rs.bodies)
		rs.bodies = append(rs.bodies, string(raw))
		rs.headers = append(rs.headers, r.Header.Clone())
		rs.mu.Unlock()
		status, payload := respond(seq, r, string(raw))
		if status == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(payload))
	}))
	t.Cleanup(rs.server.Close)
	return rs
}

func (rs *recordingServer) requestCount() int {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return len(rs.bodies)
}

func (rs *recordingServer) headerAt(i int) http.Header {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rs.headers[i]
}

func setupLifecycleLogStore(t *testing.T) *logger.Store {
	t.Helper()
	writer, flags := log.Writer(), log.Flags()
	ginWriter, ginErrorWriter := gin.DefaultWriter, gin.DefaultErrorWriter
	store, err := logger.Setup(&logger.Config{DBPath: filepath.Join(t.TempDir(), "logs.db")})
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, logger.CloseDefault())
		log.SetOutput(writer)
		log.SetFlags(flags)
		gin.DefaultWriter, gin.DefaultErrorWriter = ginWriter, ginErrorWriter
	})
	return store
}
