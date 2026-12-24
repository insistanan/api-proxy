package pipeline

import (
	"fmt"
	"runtime"
	"runtime/metrics"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"insistanan/api-proxy/internal/safety/sensitive"
)

func liveHeapBytes() int64 {
	runtime.GC()
	sample := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
	metrics.Read(sample)
	return int64(sample[0].Value.Uint64())
}

// 单代容量加一的环形输入让下一项总在旧代。旧代命中会晋升，重复同一个键只能测到一次。
func BenchmarkCredentialMemoGenerations(b *testing.B) {
	for _, limit := range []struct {
		name     string
		matches  int
		capacity int
	}{
		{"entries", 1, safetyMemoMaxEntries},
		{"matches", 8, safetyMemoMaxHits / 8},
	} {
		for _, previous := range []bool{false, true} {
			b.Run(fmt.Sprintf("%s/previous=%t", limit.name, previous), func(b *testing.B) {
				snapshot := benchSnapshot(b)
				memo := &snapshot.memo
				capacity := limit.capacity
				warm := capacity
				if previous {
					warm *= 2
				}
				texts := make([]string, warm)
				assignments := strings.Repeat(" password=sampleValue82", limit.matches)
				for i := range texts {
					texts[i] = fmt.Sprintf("ordinary project history %08d%s", i, assignments)
				}
				want := snapshot.credential.FindField("", texts[0])
				if len(want) != limit.matches {
					b.Fatalf("每段预期 %d 个命中，实际 %d", limit.matches, len(want))
				}
				before := liveHeapBytes()
				for _, input := range texts {
					text := strings.Clone(input)
					if !slices.Equal(snapshot.credentialMatches("", text, &segmentDigest{}), want) {
						b.Fatal("预热时命中区间或原值不一致")
					}
				}
				if len(memo.current) != capacity || len(memo.previous) != warm-capacity || memo.hits != capacity*limit.matches {
					b.Fatal("未按预期达到单代条目或命中上限")
				}
				for _, generation := range []map[[32]byte][]sensitive.RedactionMatch{memo.current, memo.previous} {
					for _, matches := range generation {
						for _, match := range matches {
							if match.Original != "" {
								b.Fatal("检测缓存保留了原文")
							}
						}
					}
				}
				// 用互不重复的两代测驻留堆，避免晋升后两张表共享命中切片。
				heapDelta := liveHeapBytes() - before
				if previous {
					texts = texts[capacity-1:]
				}
				miss := func() []sensitive.RedactionMatch {
					b.Fatal("预热后的工作集发生检测缓存未命中")
					return nil
				}
				b.SetBytes(int64(len(texts[0])))
				b.ReportAllocs()
				index, promotions, rotations := 0, 0, 0
				for b.Loop() {
					size := len(memo.current)
					got := memo.find('c', "", texts[index], 0, &segmentDigest{}, miss)
					if !slices.Equal(got, want) {
						b.Fatal("缓存未按本轮文本重建原值或区间")
					}
					if len(memo.current) != size {
						promotions++
						if len(memo.current) < size {
							rotations++
						}
					}
					index = (index + 1) % len(texts)
				}
				if previous && promotions != b.N || !previous && promotions != 0 || rotations != (promotions+capacity-1)/capacity {
					b.Fatalf("晋升 %d 次，换代 %d 次，访问 %d 次", promotions, rotations, b.N)
				}
				b.ReportMetric(float64(b.N-promotions)/float64(b.N), "current-hits/op")
				b.ReportMetric(float64(promotions)/float64(b.N), "previous-hits/op")
				b.ReportMetric(float64(rotations)/float64(b.N), "rotations/op")
				b.ReportMetric(float64(heapDelta), "warm-live-heap-delta-B")
			})
		}
	}
}

func processMutexWaitSeconds() float64 {
	sample := []metrics.Sample{{Name: "/sync/mutex/wait/total:seconds"}}
	metrics.Read(sample)
	return sample[0].Value.Float64()
}

// 每个协程独立采样，结束后汇总。运行时锁等待包含进程内其他锁，定位具体锁还需 mutex profile。
func benchConcurrentSafety(b *testing.B, run func(worker, iteration int) error) {
	b.Helper()
	const sampleBudget = 32768
	stride := (b.N + sampleBudget - 1) / sampleBudget
	workers := runtime.GOMAXPROCS(0)
	samples := make([][]int64, workers)
	for i := range samples {
		samples[i] = make([]int64, 0, 1+b.N/stride/workers)
	}
	var next atomic.Int64
	before := processMutexWaitSeconds()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		worker := int(next.Add(1) - 1)
		local := samples[worker]
		for i := 0; pb.Next(); i++ {
			measure := (i+worker)%stride == 0
			var start time.Time
			if measure {
				start = time.Now()
			}
			if err := run(worker, i); err != nil {
				b.Error(err)
				return
			}
			if measure {
				local = append(local, time.Since(start).Nanoseconds())
			}
		}
		samples[worker] = local
	})
	b.StopTimer()
	wait := processMutexWaitSeconds() - before
	b.ReportMetric(wait*1e9/float64(b.N), "process-mutex-wait-ns/op")
	latencies := slices.Concat(samples...)
	b.ReportMetric(float64(len(latencies)), "samples")
	if len(latencies) >= 100 {
		slices.Sort(latencies)
		for _, p := range []int{95, 99} {
			b.ReportMetric(float64(latencies[(p*len(latencies)-1)/100]), fmt.Sprintf("p%d-ns", p))
		}
	}
}

func BenchmarkCredentialMemoParallel(b *testing.B) {
	text := strings.Repeat("ordinary project history ", 64) + "password=sampleValue82"
	for _, shared := range []bool{false, true} {
		b.Run(fmt.Sprintf("shared=%t", shared), func(b *testing.B) {
			snapshot := benchSnapshot(b)
			want := snapshot.credential.FindField("", text)
			caches := make([]*contentSafetySnapshot, runtime.GOMAXPROCS(0))
			for i := range caches {
				caches[i] = snapshot
				if !shared {
					caches[i] = &contentSafetySnapshot{settings: snapshot.settings, credential: snapshot.credential}
				}
				got := caches[i].credentialMatches("", text, &segmentDigest{})
				if len(want) != 1 || !slices.Equal(got, want) || len(caches[i].memo.current) != 1 {
					b.Fatal("凭据检测缓存预热失败")
				}
			}
			b.SetBytes(int64(len(text)))
			b.ReportAllocs()
			benchConcurrentSafety(b, func(worker, _ int) error {
				if !slices.Equal(caches[worker].credentialMatches("", text, &segmentDigest{}), want) {
					return fmt.Errorf("并发检测结果与直接扫描不一致")
				}
				return nil
			})
		})
	}
}
