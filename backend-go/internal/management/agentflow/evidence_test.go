package agentflow

import (
	"bytes"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestConnectRollbackKeepsSharedPreview(t *testing.T) {
	f := newFlowFixture(t)
	source := f.native(t, nil)
	pic := testImage(t)
	source.Images = [][]byte{pic}
	first, err := f.connect(t.Context(), source, connectRequest{ID: rand.Text(), Title: "已有原图"})
	if err != nil {
		t.Fatal(err)
	}
	id := f.read(t, first.RunID).Execution.Plan.Tasks[0].Images[0]
	path := filepath.Join(f.assets, id)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	source.MessageID = "msg_occupied"
	_, err = f.connect(t.Context(), source, connectRequest{ID: rand.Text(), Title: "同会话占用冲突", NewRun: true})
	if !errors.Is(err, errOccupied) {
		t.Fatalf("登记未因占用回滚，%v", err)
	}
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("共享原图被删除或替换，%v", err)
	}
	if got, err := f.Image(id); err != nil || !bytes.Equal(got, pic) {
		t.Fatalf("共享原图不可读，%v", err)
	}
	if entries, err := os.ReadDir(f.assets); err != nil || len(entries) != 1 || entries[0].Name() != id {
		t.Fatalf("登记失败遗留临时文件，%v，%v", entries, err)
	}
	f.counts(t, 0, 0, 0)
}

func TestPutImageRefusesDamagedExistingFile(t *testing.T) {
	f := newFlowFixture(t)
	pic := testImage(t)
	id, err := f.PutImage(pic)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.assets, id)
	if err := os.WriteFile(path, []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.PutImage(pic); !errors.Is(err, ErrInvalid) {
		t.Fatalf("未拒绝同名损坏文件，%v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "damaged" {
		t.Fatalf("已有文件被覆盖，%v", err)
	}
	if files, err := os.ReadDir(f.assets); err != nil || len(files) != 1 {
		t.Fatalf("写入失败后临时文件未清理，%v", err)
	}
}

func TestPartialObservationPreservesDeliveryOnly(t *testing.T) {
	f := newFlowFixture(t)
	f.addTask("next", "agent-1", "task-1")
	f.driver.onObserve = func(ObserveRequest) (ObserveResult, error) {
		return ObserveResult{Delivered: true, State: ObserveEnded, EndOutcome: OutcomeSucceeded, EndIdle: "msg_unconfirmed"}, errors.New("模拟表单读取断线")
	}
	run := f.start(t)
	step := run.Execution.step("task-1")
	if !step.Sent || step.Phase != TurnUnknown || !step.InFlight || run.Execution.session(step.SessionKey).EndIdle != "" {
		t.Fatalf("观察失败后投递或结束事实错误，%+v", step)
	}
	run = f.report(t, run, "task-1", FeedbackFinish, "已交付")
	f.counts(t, 1, 1, 0)
	run = f.observe(t, run, "task-1", ObserveResult{State: ObserveUnknown})
	if !run.Execution.step("task-1").Sent {
		t.Fatal("后续未确认的观察撤销了原投递")
	}
	f.counts(t, 1, 1, 0)
	f.end(t, run, "task-1", OutcomeSucceeded)
	f.counts(t, 1, 2, 0)
}
