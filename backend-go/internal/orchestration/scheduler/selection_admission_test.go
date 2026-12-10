package scheduler

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/circuit"
)

func TestSelection_FallsBackOnlyWhenMatchedPoolCannotAdmit(t *testing.T) {
	for _, scenario := range []string{"open", "probe-busy", "probe-available", "unhealthy"} {
		t.Run(scenario, func(t *testing.T) {
			sch, cleanup := createTestScheduler(t, config.Config{
				MessagePools: []config.ChannelPool{
					{ID: "matched", Name: "Matched", ModelMatcher: "model", Priority: 1},
					{ID: config.DefaultChannelPoolID, Name: "Default", ModelMatcher: "*", Priority: 2},
				},
				Upstream: []config.UpstreamConfig{
					{UpstreamIdentity: config.UpstreamIdentity{ID: "primary", Name: "primary", PoolID: "matched", BaseURL: "https://primary.example", APIKeys: []string{"primary"}}, UpstreamScheduling: config.UpstreamScheduling{Status: "active", Priority: 1}},
					{UpstreamIdentity: config.UpstreamIdentity{ID: "fallback", Name: "fallback", PoolID: config.DefaultChannelPoolID, BaseURL: "https://fallback.example", APIKeys: []string{"fallback"}}, UpstreamScheduling: config.UpstreamScheduling{Status: "active", Priority: 1}},
				},
			})
			t.Cleanup(cleanup)
			synctest.Test(t, func(t *testing.T) {
				manager := circuit.NewManager(circuit.Config{FailureThreshold: 1, MinRequests: 1, Cooldown: time.Minute, SuccessThreshold: 1}, true)
				sch.SetCircuitManager(manager)
				wantIndex := 0
				if scenario == "unhealthy" {
					for range 10 {
						sch.MetricsManager(ChannelKindMessages).RecordFailure("https://primary.example", "primary", 0)
					}
				} else {
					manager.RecordFailure("messages", 0)
					if scenario != "open" {
						time.Sleep(time.Minute)
					}
					if scenario == "probe-busy" {
						probe := manager.Allow("messages", 0)
						require.True(t, probe.Probe)
						defer manager.RecordNeutralGeneration("messages", 0, probe.Generation)
					}
					if scenario == "open" || scenario == "probe-busy" {
						wantIndex = 1
					}
				}
				selected, err := sch.SelectChannel(context.Background(), "", nil, ChannelKindMessages, "model")
				require.NoError(t, err)
				require.Equal(t, wantIndex, selected.ChannelIndex)
				require.EqualValues(t, 1, sch.GetChannelInFlight(ChannelKindMessages, wantIndex))
				if scenario == "unhealthy" {
					require.Equal(t, "fallback", selected.Reason, "仍可探测的命中分组应优先于兜底分组")
				}
				selected.Permit.Release()
				require.Zero(t, sch.GetChannelInFlight(ChannelKindMessages, wantIndex))
			})
		})
	}
}

func TestSelection_ExplicitTargetsShareCircuitAdmission(t *testing.T) {
	for _, entry := range []string{"conversation", "mapping", "vision", "vision-public", "vision-pool"} {
		t.Run(entry, func(t *testing.T) {
			sch, cleanup := createTestScheduler(t, config.Config{Upstream: []config.UpstreamConfig{
				{UpstreamIdentity: config.UpstreamIdentity{ID: "primary", Name: "primary", BaseURL: "https://primary.example", APIKeys: []string{"primary"}}, UpstreamScheduling: config.UpstreamScheduling{Status: "active", ExcludeFromConversation: entry == "vision-public"}, UpstreamVision: config.UpstreamVision{VisionCapable: true}},
				{UpstreamIdentity: config.UpstreamIdentity{ID: "other", Name: "other", BaseURL: "https://other.example", APIKeys: []string{"other"}}, UpstreamScheduling: config.UpstreamScheduling{Status: "active"}},
			}})
			t.Cleanup(cleanup)
			registry := conversation.NewRegistry()
			t.Cleanup(func() { registry.Stop() })
			record, observeErr := registry.ObserveRequestWithError(context.Background(), conversation.Observation{APIKind: "messages", ConversationID: "fixed-admission"})
			if observeErr != nil {
				t.Fatal(observeErr)
			}
			_, err := registry.SetRouteOverride(context.Background(), record.ID, "messages", 0, "primary", "primary")
			require.NoError(t, err)
			sch.SetConversationRegistry(registry)
			selectTarget := func() (*SelectionResult, error) {
				switch entry {
				case "mapping":
					return sch.SelectMappedChannel(ChannelKindMessages, "primary")
				case "vision":
					return sch.SelectVisionChannel(context.Background(), ChannelKindMessages, "primary", config.DefaultChannelPoolID)
				case "vision-public", "vision-pool":
					var candidates []*SelectionResult
					if entry == "vision-public" {
						candidates = sch.ListPublicVisionChannels(context.Background(), "")
					} else {
						candidates = sch.ListPoolVisionChannels(context.Background(), ChannelKindMessages, "", config.DefaultChannelPoolID)
					}
					require.Len(t, candidates, 1)
					selected, err := sch.AdmitChannelCandidate(context.Background(), candidates[0])
					require.Nil(t, candidates[0].Permit, "准入不得修改列表候选")
					return selected, err
				default:
					return sch.SelectChannel(context.Background(), record.ID, nil, ChannelKindMessages, "model")
				}
			}
			synctest.Test(t, func(t *testing.T) {
				manager := circuit.NewManager(circuit.Config{FailureThreshold: 1, MinRequests: 1, Cooldown: time.Minute, SuccessThreshold: 1}, true)
				sch.SetCircuitManager(manager)
				manager.RecordFailure("messages", 0)
				selected, err := selectTarget()
				require.Error(t, err)
				require.True(t, IsCandidateUnavailable(err))
				require.Nil(t, selected, "固定目标熔断时不得转到其他渠道")
				require.Zero(t, sch.GetChannelInFlight(ChannelKindMessages, 0))
				time.Sleep(time.Minute)
				first, err := selectTarget()
				require.NoError(t, err)
				require.Equal(t, 0, first.ChannelIndex)
				require.Equal(t, 1, manager.SnapshotEntry("messages", 0).HalfOpenInFlight)
				second, err := selectTarget()
				require.Error(t, err)
				require.Nil(t, second)
				require.EqualValues(t, 1, sch.GetChannelInFlight(ChannelKindMessages, 0))
				first.Permit.Release()
				require.Zero(t, manager.SnapshotEntry("messages", 0).HalfOpenInFlight)
				third, err := selectTarget()
				require.NoError(t, err)
				third.Permit.RecordHealthSuccess()
				third.Permit.Release()
				require.Equal(t, circuit.StateClosed, manager.SnapshotEntry("messages", 0).State)
				require.Zero(t, sch.GetChannelInFlight(ChannelKindMessages, 0))
			})
		})
	}
}

func TestSelection_AllChannelsOpenTriggersFallbackProbe(t *testing.T) {
	sch, cleanup := createTestScheduler(t, config.Config{
		Upstream: []config.UpstreamConfig{
			{UpstreamIdentity: config.UpstreamIdentity{ID: "ch0", Name: "ch0", BaseURL: "https://ch0.example", APIKeys: []string{"k0"}}, UpstreamScheduling: config.UpstreamScheduling{Status: "active", Priority: 1}},
			{UpstreamIdentity: config.UpstreamIdentity{ID: "ch1", Name: "ch1", BaseURL: "https://ch1.example", APIKeys: []string{"k1"}}, UpstreamScheduling: config.UpstreamScheduling{Status: "active", Priority: 2}},
		},
	})
	t.Cleanup(cleanup)

	synctest.Test(t, func(t *testing.T) {
		manager := circuit.NewManager(circuit.Config{
			FailureThreshold:   1,
			MinRequests:        1,
			Cooldown:           time.Minute,
			SuccessThreshold:   1,
			FailureMergeWindow: -1,
		}, true)
		sch.SetCircuitManager(manager)

		// ch0 先熔断，10s 后 ch1 再熔断；ch0 剩余冷却更短。
		manager.RecordFailure("messages", 0)
		time.Sleep(10 * time.Second)
		manager.RecordFailure("messages", 1)

		// 第一次选渠：应选中剩余冷却更短的 ch0 作为兜底探测。
		first, err := sch.SelectChannel(context.Background(), "", nil, ChannelKindMessages, "model")
		require.NoError(t, err)
		require.Equal(t, 0, first.ChannelIndex)
		require.Equal(t, "circuit_fallback_probe", first.Reason)

		// ch0 探测在途期间，第二次选渠应落到 ch1 兜底探测。
		second, err := sch.SelectChannel(context.Background(), "", nil, ChannelKindMessages, "model")
		require.NoError(t, err)
		require.Equal(t, 1, second.ChannelIndex)
		require.Equal(t, "circuit_fallback_probe", second.Reason)

		// 两个渠道探测名额均被占用时，第三次应拒绝。
		_, err = sch.SelectChannel(context.Background(), "", nil, ChannelKindMessages, "model")
		require.Error(t, err)

		// 首个兜底探测成功并释放后，ch0 应恢复 Closed。
		first.Permit.RecordHealthSuccess()
		first.Permit.Release()
		second.Permit.RecordHealthNeutral()
		second.Permit.Release()
		require.Equal(t, circuit.StateClosed, manager.SnapshotEntry("messages", 0).State)
		require.Equal(t, circuit.StateOpen, manager.SnapshotEntry("messages", 1).State)
	})
}
