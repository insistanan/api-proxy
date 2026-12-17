package pipeline

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/safety/sensitive"
)

type batchTestRecorder struct {
	gateTestRecorder
	batches []int
	err     error
}

func (r *batchTestRecorder) RecordBatch(_ context.Context, entries []sensitive.BlockedLog) error {
	r.batches = append(r.batches, len(entries))
	return r.err
}

func TestSafetyAuditBatch_ReferenceBytesTriggerFlush(t *testing.T) {
	const budget = 1 << 20
	entry := sensitive.BlockedLog{
		MaskRef:     strings.TrimSuffix(strings.Repeat("AUDIT_EMAIL_ABCDEFGHIJKLM_END\n", sensitive.MaxAuditRefsPerEvent), "\n"),
		MaskRefKind: sensitive.MaskRefKindAudit, ConfigMode: "mask", Stage: "response", ActualAction: "audited",
		Source: "tool_argument", Path: "input[0]",
	}
	for _, delta := range []int{-1, 0, 1} {
		t.Run(strconv.Itoa(delta), func(t *testing.T) {
			recorder := &batchTestRecorder{}
			batch := &safetyAuditBatch{recorder: recorder, deduper: newSafetyEventDeduper()}
			// 前一条填到只剩一条含多引用事件的空间，分别落在边界两侧。
			cost := len("second") + len(entry.MaskRef) + len("auditmaskresponseauditedtool_argumentinput[0]") + 32
			first := sensitive.BlockedLog{PromptSnippet: strings.Repeat("x", budget-cost-len("first")-32+delta)}
			require.NoError(t, batch.add(t.Context(), "first", first))
			require.Empty(t, recorder.batches)
			require.NoError(t, batch.add(t.Context(), "second", entry))
			switch delta {
			case -1:
				require.Empty(t, recorder.batches)
				require.False(t, batch.deduper.contains("first"))
			case 0:
				require.Equal(t, []int{2}, recorder.batches)
				require.True(t, batch.deduper.contains("second"))
			case 1:
				require.Equal(t, []int{1}, recorder.batches)
				require.True(t, batch.deduper.contains("first"))
				require.False(t, batch.deduper.contains("second"))
			}
			require.NoError(t, batch.flush(t.Context()))
			require.True(t, batch.deduper.contains("second"))
			require.Empty(t, batch.pending)
			require.Zero(t, batch.bytes)
		})
	}
}

func TestSafetyAuditBatch_FailureLeavesDedupUnpublished(t *testing.T) {
	failure := errors.New("批量提交失败")
	recorder := &batchTestRecorder{err: failure}
	deduper := newSafetyEventDeduper()
	batch := &safetyAuditBatch{recorder: recorder, deduper: deduper}
	meta := HookContext{auditBatch: batch, eventDeduper: deduper}
	for i := range 256 {
		require.NoError(t, batch.add(t.Context(), strconv.Itoa(i), sensitive.BlockedLog{}))
	}
	require.True(t, meta.safetyEventSeen("0"))
	require.False(t, deduper.contains("0"))
	require.ErrorIs(t, batch.add(t.Context(), "next", sensitive.BlockedLog{}), failure)
	require.ErrorIs(t, batch.flush(t.Context()), failure)
	require.Equal(t, []int{256}, recorder.batches)
	require.False(t, deduper.contains("0"))
	require.False(t, deduper.hasUnassigned())
	require.False(t, meta.safetyEventSeen("next"))

	recorder.err = nil
	retry := &safetyAuditBatch{recorder: recorder, deduper: deduper}
	require.NoError(t, retry.add(t.Context(), "0", sensitive.BlockedLog{PromptSnippet: strings.Repeat("x", 1<<20)}))
	require.Equal(t, []int{256, 1}, recorder.batches)
	require.True(t, deduper.contains("0"))
	require.True(t, deduper.hasUnassigned())
}
