package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRelayRetriesAffinityChannelBeforeUsingFallbackBudget(t *testing.T) {
	const modelName = "affinity-retry-test"
	prices := ratio_setting.ModelPrice2JSONString()
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"affinity-retry-test":0}`))
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(prices)) })
	quota := operation_setting.GetQuotaSetting()
	originalFreeModelPreConsume := quota.EnableFreeModelPreConsume
	quota.EnableFreeModelPreConsume = false
	t.Cleanup(func() { quota.EnableFreeModelPreConsume = originalFreeModelPreConsume })

	originalMemoryCache, originalRetryTimes := common.MemoryCacheEnabled, common.RetryTimes
	common.MemoryCacheEnabled, common.RetryTimes = false, 2
	originalStreamingTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() {
		common.MemoryCacheEnabled, common.RetryTimes = originalMemoryCache, originalRetryTimes
		constant.StreamingTimeout = originalStreamingTimeout
	})
	service.InitHttpClient()

	for _, tc := range []struct {
		name         string
		retryCount   *int
		seed         bool
		seedTiers    bool
		memoryCache  bool
		autoBan      bool
		responses    []int
		want         []string
		stream       bool
		ignoredCodes *[]int
		wantStatus   int
		wantDisabled bool
	}{
		{name: "default retry keeps the preferred channel enabled", seed: true, autoBan: true, responses: []int{502, 200}, want: []string{"primary", "primary"}},
		{name: "configured count permits multiple retries", retryCount: common.GetPointer(2), seed: true, responses: []int{502, 503, 200}, want: []string{"primary", "primary", "primary"}},
		{name: "authentication failure moves to fallback", seed: true, responses: []int{401, 200}, want: []string{"primary", "backup"}},
		{name: "a cache miss uses normal fallback", responses: []int{502, 200}, want: []string{"primary", "backup"}},
		{name: "explicit zero uses normal fallback", retryCount: common.GetPointer(0), seed: true, responses: []int{502, 200}, want: []string{"primary", "backup"}},
		{name: "both fallback attempts remain available", retryCount: common.GetPointer(1), seed: true, autoBan: true, responses: []int{502, 502, 502, 200}, want: []string{"primary", "primary", "backup", "last"}, wantDisabled: true},
		{name: "fallback binding survives primary recovery and has its own retry", seedTiers: true, responses: []int{502, 502, 502, 200}, want: []string{"primary", "backup", "primary", "primary", "primary", "backup", "backup"}},
		{name: "fallback binding survives primary recovery with memory cache", seedTiers: true, memoryCache: true, responses: []int{502, 502, 502, 200}, want: []string{"primary", "backup", "primary", "primary", "primary", "backup", "backup"}},
		{name: "missing usage after writing stream retries the preferred channel", seed: true, responses: []int{502, 200}, want: []string{"primary", "primary"}, stream: true},
		{name: "health statistics ignore 400 by default", autoBan: true, responses: []int{400}, want: []string{"primary"}, wantStatus: 400},
		{name: "an empty ignore list counts 400 as a channel failure", autoBan: true, responses: []int{400}, want: []string{"primary"}, wantStatus: 400, ignoredCodes: &[]int{}, wantDisabled: true},
		{name: "a custom ignore list leaves the channel enabled after a 503 and fallback", autoBan: true, responses: []int{503, 200}, want: []string{"primary", "backup"}, ignoredCodes: &[]int{503}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupModelListControllerTestDB(t)
			common.MemoryCacheEnabled = tc.memoryCache
			t.Cleanup(func() { common.MemoryCacheEnabled = false })
			require.NoError(t, db.AutoMigrate(&model.Log{}, &model.ChannelHealthState{}))
			user := model.User{Username: "affinity-retry", Status: common.UserStatusEnabled, Group: "default", Role: common.RoleRootUser}
			require.NoError(t, db.Create(&user).Error)

			var mu sync.Mutex
			var attempts []string
			responses := tc.responses
			if tc.seed {
				responses = append([]int{http.StatusOK}, responses...)
			}
			if tc.seedTiers {
				responses = append([]int{http.StatusBadGateway, http.StatusOK, http.StatusOK}, responses...)
			}
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				attempts = append(attempts, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
				w.Header().Set("Content-Type", "application/json")
				if len(attempts) > len(responses) {
					http.Error(w, "unexpected attempt", http.StatusBadRequest)
					return
				}
				status := responses[len(attempts)-1]
				if tc.stream {
					w.Header().Set("Content-Type", "text/event-stream")
					if status == http.StatusBadGateway {
						fmt.Fprintf(w, "data: %s\n\n", `{"choices":[{"delta":{"content":"partial before retry"}}]}`)
						fmt.Fprintf(w, "data: %s\n\n", `{"choices":[{"delta":{},"finish_reason":"stop"}]}`)
					} else {
						fmt.Fprintf(w, "data: %s\n\n", `{"choices":[{"delta":{"content":"ok"}}]}`)
						fmt.Fprintf(w, "data: %s\n\n", `{"choices":[],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
					}
					fmt.Fprint(w, "data: [DONE]\n\n")
					return
				}
				w.WriteHeader(status)
				if status != http.StatusOK {
					fmt.Fprint(w, `{"error":{"message":"upstream test error","type":"upstream_error"}}`)
					return
				}
				fmt.Fprint(w, `{"id":"chatcmpl_test","object":"chat.completion","model":"affinity-retry-test","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
			}))
			defer upstream.Close()

			for i, key := range []string{"primary", "backup", "last"} {
				channel := model.Channel{
					Id: 500 + i, Name: key, Key: key, Models: modelName, Group: "default",
					Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled,
					BaseURL: common.GetPointer(upstream.URL), Priority: common.GetPointer(int64(3 - i)),
					AutoBan: common.GetPointer(0),
				}
				if i == 0 || (i == 1 && tc.seedTiers) {
					settings := dto.ChannelSettings{
						AffinityRetryCount: tc.retryCount,
						ChannelAffinity:    &dto.ChannelAffinityPolicy{Enabled: true, KeySource: "gjson", KeyName: "prompt_cache_key", TTLSeconds: 3600},
					}
					if tc.autoBan {
						channel.AutoBan = common.GetPointer(1)
						settings.HealthPolicy = &dto.ChannelHealthPolicy{
							ConsecutiveFailures: 1, WindowMinutes: 10, MinSamples: 1,
							RecoveryTimeoutSeconds: 120, RecoveryChecks: 2,
							IgnoredStatusCodes: tc.ignoredCodes,
						}
					}
					channel.SetSetting(settings)
				}
				require.NoError(t, channel.Insert())
			}
			model.InitChannelCache()

			router := gin.New()
			router.POST("/v1/chat/completions", func(c *gin.Context) {
				common.SetContextKey(c, constant.ContextKeyUserId, user.Id)
				common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
				common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
				c.Next()
			}, middleware.Distribute(), func(c *gin.Context) {
				Relay(c, types.RelayFormatOpenAI)
			})
			call := func(wantStatus int) string {
				body, err := common.Marshal(map[string]any{
					"model": modelName, "prompt_cache_key": t.Name() + "/" + upstream.URL,
					"messages": []map[string]string{{"role": "user", "content": "test"}},
					"stream":   tc.stream,
				})
				require.NoError(t, err)
				req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(body)))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				require.Equal(t, wantStatus, rec.Code, rec.Body.String())
				return rec.Body.String()
			}
			if tc.seed {
				call(http.StatusOK)
			}
			if tc.seedTiers {
				call(http.StatusOK) // Establish the fallback binding after the primary fails.
				call(http.StatusOK) // Return to the primary and establish its separate binding.
			}
			wantStatus := tc.wantStatus
			if wantStatus == 0 {
				wantStatus = http.StatusOK
			}
			body := call(wantStatus)
			if tc.stream {
				require.Contains(t, body, "partial before retry")
			}
			mu.Lock()
			got := append([]string(nil), attempts...)
			mu.Unlock()
			if tc.seed {
				got = got[1:]
			}
			require.Equal(t, tc.want, got)
			if tc.wantDisabled {
				var primary model.Channel
				require.NoError(t, db.First(&primary, 500).Error)
				require.Equal(t, common.ChannelStatusAutoDisabled, primary.Status)
			} else {
				var primary model.Channel
				require.NoError(t, db.First(&primary, 500).Error)
				require.Equal(t, common.ChannelStatusEnabled, primary.Status)
			}
		})
	}
}

func TestDistributeSkipsAffinityForOptedOutChannel(t *testing.T) {
	const route = "/v1/chat/completions"
	const modelName = "test-affinity-opt-out"
	const optedOutOnly = "test-affinity-opt-out-only"
	setupModelListControllerTestDB(t)
	originalMemoryCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() { common.MemoryCacheEnabled = originalMemoryCache })

	preferred := model.Channel{
		Id: 510, Name: "preferred", Key: "test-preferred", Models: modelName, Group: "default",
		Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Priority: common.GetPointer(int64(2)),
	}
	preferred.SetSetting(dto.ChannelSettings{ChannelAffinity: &dto.ChannelAffinityPolicy{
		Enabled: true, KeySource: "request_header", KeyName: "X-Affinity-Test", TTLSeconds: 60,
	}})
	require.NoError(t, preferred.Insert())
	optedOut := model.Channel{
		Id: 511, Name: "opted-out", Key: "test-opted-out", Models: modelName + "," + optedOutOnly, Group: "default",
		Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Priority: common.GetPointer(int64(1)),
	}
	require.NoError(t, optedOut.Insert())

	router := gin.New()
	var hits []bool
	router.POST(route, func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		c.Next()
	}, middleware.Distribute(), func(c *gin.Context) {
		hits = append(hits, service.IsChannelSelectedByAffinity(c, c.GetInt("channel_id")))
		c.String(http.StatusOK, "%d", c.GetInt("channel_id"))
	})

	makeRequest := func(model, key string) *http.Request {
		req := httptest.NewRequest(http.MethodPost, route, strings.NewReader(fmt.Sprintf(`{"model":%q}`, model)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Affinity-Test", key)
		return req
	}
	key := fmt.Sprint(time.Now().UnixNano())
	for _, test := range []struct {
		model   string
		channel int
	}{
		{modelName, preferred.Id},
		{modelName, preferred.Id},
		{optedOutOnly, optedOut.Id},
		{optedOutOnly, optedOut.Id},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, makeRequest(test.model, key))
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, fmt.Sprint(test.channel), rec.Body.String())
	}
	require.Equal(t, []bool{false, true, false, false}, hits)
}
