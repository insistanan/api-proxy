package agentflow

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestJoin_ImportsOnlyVerifiedImagesOnFirstTask(t *testing.T) {
	for _, relay := range []bool{false, true} {
		t.Run(fmt.Sprintf("relay=%t", relay), func(t *testing.T) {
			f := newFlowFixture(t)
			ctx := t.Context()
			const key = "skill-images"
			var picture bytes.Buffer
			if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
				t.Fatal(err)
			}
			digest := fmt.Sprintf("%x", sha256.Sum256(picture.Bytes()))
			wrong := strings.Repeat("a", 64)
			for _, hash := range []string{digest, wrong} {
				path := filepath.Join(filepath.Dir(f.assets), ".join-"+key+"-"+hash)
				if err := os.WriteFile(path, picture.Bytes(), 0600); err != nil {
					t.Fatal(err)
				}
			}
			input := map[string]any{
				"client": f.driver.ID(), "script": "test-script", "title": "核对图片", "workspace": t.TempDir(),
				"sessionId": "session-a", "messageId": "native-input", "previousIdle": "", "model": "example/original",
				"imageHashes": []string{digest, wrong, strings.Repeat("b", 64)}, "missingImages": 1,
				"prompt": "@agent-orchestration 核对 [Image 1]",
			}
			if relay {
				input["prompt"] = "@agent-orchestration 核对 [Image 1]，完成后让 example/review 汇总"
				input["followups"] = []nativeFollowup{{"example/review", "汇总"}}
			}
			payload, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.db.ExecContext(ctx, `INSERT INTO flow_joins(id,payload,expires) VALUES (?,?,?)`,
				key, string(payload), time.Now().Add(time.Minute).UnixMilli()); err != nil {
				t.Fatal(err)
			}
			if err := f.join(ctx, joinRequest{key, string(payload)}); err != nil {
				t.Fatal(err)
			}
			first := f.expectCall(t, "observe")
			if len(first.Images) != 0 || first.Prompt != "" {
				t.Fatal("原生接入不应重新发送输入或图片")
			}
			detail, err := f.GetRun(ctx, key)
			if err != nil {
				t.Fatal(err)
			}
			graph := detail.Run.Graph
			images := graph.node("task-1").Images
			if len(images) != 1 || images[0] != digest+".png" || detail.Run.Execution.Steps[0].MissingImages != 3 {
				t.Fatalf("图片引用或未保存计数错误：%v，%+v", images, detail.Run.Execution.Steps[0])
			}
			if data, err := f.Image(images[0]); err != nil || !bytes.Equal(data, picture.Bytes()) {
				t.Fatalf("无法预览首步图片：%v", err)
			}
			if relay {
				f.notify(t, first.ID, "succeeded", EventCompleted, "图片已核对")
				f.advanceRun(t, detail.Run, "", "")
				next := f.expectCall(t, "resume")
				if len(graph.node("task-2").Images) != 0 || len(next.Images) != 0 || !strings.Contains(next.Prompt, "图片已核对") {
					t.Fatal("接力应该只传递交付内容，不重新附带首步图片")
				}
			}
		})
	}
}

func TestJoin_OnlyObservesExistingNativeTurn(t *testing.T) {
	f := newFlowFixture(t)
	ctx := t.Context()
	const runID = "skill-native"
	join := func(id, script string) {
		t.Helper()
		payload, err := json.Marshal(map[string]string{
			"client": f.driver.ID(), "script": script, "title": "原生任务", "prompt": "原生输入",
			"workspace": t.TempDir(), "model": "provider/original", "thinkingLevel": "default",
			"sessionId": "native-session", "messageId": "native-input", "previousIdle": "previous-end",
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.db.ExecContext(ctx, `INSERT INTO flow_joins(id,payload,expires) VALUES (?,?,?)`,
			id, string(payload), time.Now().Add(time.Minute).UnixMilli()); err != nil {
			t.Fatal(err)
		}
		if err := f.tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	join("skill-wrong-copy", "other-script")
	f.expectCall(t, "")
	join(runID, "test-script")
	observe := f.expectCall(t, "observe")
	detail, err := f.GetRun(ctx, runID)
	if err != nil {
		t.Fatal(err)
	}
	step := detail.Run.Execution.step("task-1")
	if step == nil || step.Turn != observe.ID || step.SessionID != "native-session" || step.MessageID != "native-input" ||
		!step.Sent || step.Model != "provider/original" || step.ThinkingLevel != "default" || observe.InspectOnly || observe.Prompt != "" {
		t.Fatalf("未按原生输入接入：%+v，%+v", step, observe)
	}
	var previous string
	var delivered bool
	if err := f.db.QueryRowContext(ctx, `SELECT previous_idle,delivery_confirmed FROM flow_turn_boundaries WHERE turn_id=?`,
		step.Turn).Scan(&previous, &delivered); err != nil || previous != "previous-end" || !delivered {
		t.Fatalf("未保存接入边界：%q, %v, %v", previous, delivered, err)
	}
	join("skill-duplicate", "test-script")
	f.expectCall(t, "")
	if _, err := f.db.ExecContext(ctx, `UPDATE flow_turns SET phase='succeeded',dirty=1 WHERE id=?`, step.Turn); err != nil {
		t.Fatal(err)
	}
	join("skill-replayed", "test-script")
	f.expectCall(t, "")
	runs, err := f.ListRuns(ctx, 10)
	if err != nil || len(runs) != 1 || runs[0].ID != runID {
		t.Fatalf("错误副本或重复接入创建了多余运行：%+v, %v", runs, err)
	}
	for id, want := range map[string]string{"skill-wrong-copy": "未启用", "skill-duplicate": "已有受管轮次", "skill-replayed": "已有受管轮次"} {
		var reason string
		if err := f.db.QueryRowContext(ctx, "SELECT error FROM flow_joins WHERE id=?", id).Scan(&reason); err != nil || !strings.Contains(reason, want) {
			t.Fatalf("接入未返回明确失败原因：%s, %s, %v", id, reason, err)
		}
	}
}
