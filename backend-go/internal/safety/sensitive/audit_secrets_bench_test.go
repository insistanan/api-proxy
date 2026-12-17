package sensitive

import (
	"fmt"
	"testing"
)

// 每次操作写入一条事件已经去重、限额后的原值。两组使用相同的输入和加密路径。
func BenchmarkAuditSecretWrites(b *testing.B) {
	for _, count := range []int{1, MaxAuditRefsPerEvent} {
		for _, reuse := range []bool{false, true} {
			b.Run(fmt.Sprintf("values=%d/reuse=%t", count, reuse), func(b *testing.B) {
				store, _ := newMappingTestEnv(b)
				b.Cleanup(func() {
					if err := store.Close(); err != nil {
						b.Error(err)
					}
				})
				ctx := b.Context()
				// 单写连接的 total_changes() 包括更新。另查行数区分插入和复用。
				stats := func() (int64, int) {
					var changed int64
					var rows int
					if err := store.db.QueryRowContext(ctx, `SELECT total_changes(), COUNT(*) FROM audit_secret_refs`).Scan(&changed, &rows); err != nil {
						b.Fatal(err)
					}
					return changed, rows
				}
				const events = 256
				values := make([]string, events*count)
				for i := range values {
					values[i] = fmt.Sprintf("person%06d@example.org", i)
				}
				write := func(target *MappingStore, event int) {
					for _, value := range values[event*count : (event+1)*count] {
						ref, err := target.PutAuditSecret(ctx, value, "EMAIL")
						if err != nil || ref == "" {
							b.Fatalf("独立审计引用写入失败 %v", err)
						}
					}
				}
				probeStore, probe := newMappingSQLProbe(b, store)
				if reuse {
					write(probeStore, 0)
					for i := range events {
						write(store, i)
					}
				}
				probe.calls = 0
				write(probeStore, 0)
				before, rows := stats()
				var changes int64
				check := func(n int) {
					after, current := stats()
					wantRows := rows
					if !reuse {
						wantRows += n * count
					}
					if current != wantRows || after-before != int64(n*count) {
						b.Fatalf("审计库行数 %d，变更 %d，预期 %d 和 %d", current, after-before, wantRows, n*count)
					}
					changes += after - before
				}
				b.ReportAllocs()
				i := 0
				for b.Loop() {
					if i == events {
						b.StopTimer()
						check(i)
						if !reuse {
							if _, err := store.db.ExecContext(ctx, `DELETE FROM audit_secret_refs`); err != nil {
								b.Fatal(err)
							}
						}
						before, rows = stats()
						i = 0
						b.StartTimer()
					}
					write(store, i)
					i++
				}
				check(i)
				b.ReportMetric(float64(probe.calls), "driver-calls/event")
				b.ReportMetric(float64(changes)/float64(b.N), "changed-rows/op")
			})
		}
	}
}
