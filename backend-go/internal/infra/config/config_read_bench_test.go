package config

import (
	"sync"
	"testing"
	"time"
)

func BenchmarkConfigSettingsRead(b *testing.B) {
	cm := &ConfigManager{}
	cm.publishConfigLocked(Config{Settings: SettingsConfig{Gateway: DefaultGatewaySettings()}})
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_ = cm.GetGatewaySettings()
	}
}

func BenchmarkConfigReadWithWriteTransaction(b *testing.B) {
	cm := &ConfigManager{}
	cm.publishConfigLocked(Config{Settings: SettingsConfig{Gateway: DefaultGatewaySettings()}})
	stop := make(chan struct{})
	var worker sync.WaitGroup
	worker.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			cm.mu.Lock()
			time.Sleep(200 * time.Microsecond)
			cm.mu.Unlock()
			time.Sleep(200 * time.Microsecond)
		}
	})
	b.Cleanup(func() { close(stop); worker.Wait() })
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			_ = cm.GetGatewaySettings()
		}
	})
}
