package forest

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	domain "insistanan/api-proxy/internal/management/forest"
	"insistanan/api-proxy/internal/protocol/tokenusage"
)

type emptyUsage struct{}

func (emptyUsage) Credits(context.Context, int64) ([]tokenusage.Credit, error) { return nil, nil }
func (emptyUsage) GrowthDate(t time.Time) string                               { return t.UTC().Format("2006-01-02") }
func (emptyUsage) GrowthBaseline(context.Context, time.Time) (int64, bool, error) {
	return 0, true, nil
}
func (emptyUsage) GrowthReplayBoundary(context.Context) (int64, int64, error) { return 0, 0, nil }
func (emptyUsage) LatestGrowthUsage(context.Context) (int64, error)           { return 0, nil }
func (emptyUsage) PreviousGrowthUsage(context.Context, int64) (int64, error)  { return 0, nil }

func TestForestRoutes_SceneConditionalReadsValidationAndMissingObjects(t *testing.T) {
	store, err := domain.Open(filepath.Join(t.TempDir(), "forest.db"), emptyUsage{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	now := time.Now()
	timer, err := store.ChangeTimer(context.Background(), domain.TimerCommand{Action: "focus", Minutes: 50}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ChangeTimer(context.Background(), domain.TimerCommand{Revision: timer.Revision, Action: "finish-focus"}, now.Add(50*time.Minute)); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	Register(router.Group("/admin"), store)
	request := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/admin/forest"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		return rec
	}
	rec := request("GET", "/scene", "")
	if rec.Code != 200 {
		t.Fatalf("scene: %d %s", rec.Code, rec.Body.String())
	}
	var scene domain.Scene
	if err := json.Unmarshal(rec.Body.Bytes(), &scene); err != nil {
		t.Fatal(err)
	}
	if len(scene.Trees) != 1 {
		t.Fatal("计时树未进入场景")
	}
	for _, test := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/scene?since=" + strconv.FormatInt(scene.Revision, 10), "", 204},
		{"GET", "/scene?since=bad", "", 400},
		{"GET", "/trees/999999", "", 404},
		{"GET", "/events/missing", "", 404},
		{"PATCH", "/trees/999999", `{"name":"x"}`, 404},
		{"PATCH", "/trees/1", `{"x":10000,"y":0}`, 400},
		{"PATCH", "/trees/1", `{"x":0,"y":0}`, 204},
		{"PATCH", "/trees/1", `{"x":150}`, 400},
		{"PATCH", "/trees/1", `{"x":239,"y":0}`, 204},
	} {
		t.Run(test.method+test.path, func(t *testing.T) {
			rec := request(test.method, test.path, test.body)
			if rec.Code != test.status {
				t.Fatalf("status=%d want=%d %s", rec.Code, test.status, rec.Body.String())
			}
		})
	}
	rec = request("GET", "/timer", "")
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &timer); err != nil {
		t.Fatal(err)
	}
	rec = request("POST", "/auto-break", `{"revision":`+strconv.FormatInt(timer.Revision, 10)+`,"action":"disable"}`)
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	var updated domain.Timer
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Auto.Enabled || updated.Revision != timer.Revision+1 {
		t.Fatal("auto-break 响应未更新计时修订")
	}
}
