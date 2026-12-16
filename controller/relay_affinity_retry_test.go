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
	originalAutoDisable := common.AutomaticDisableChannelEnabled
	common.MemoryCacheEnabled, common.RetryTimes = false, 2
	common.AutomaticDisableChannelEnabled = true
	t.Cleanup(func() {
		common.MemoryCacheEnabled, common.RetryTimes = originalMemoryCache, originalRetryTimes
		common.AutomaticDisableChannelEnabled = originalAutoDisable
	})
	originalDisableStatuses := operation_setting.AutomaticDisableStatusCodesToString()
	require.NoError(t, operation_setting.AutomaticDisableStatusCodesFromString("502"))
	t.Cleanup(func() {
		require.NoError(t, operation_setting.AutomaticDisableStatusCodesFromString(originalDisableStatuses))
	})
	affinity := operation_setting.GetChannelAffinitySetting()
	originalAffinity := *affinity
	affinity.Enabled = true
	affinity.SwitchOnSuccess = true
	affinity.Rules = []operation_setting.ChannelAffinityRule{{
		Name:       "retry-test",
		ModelRegex: []string{"^" + modelName + "$"},
		KeySources: []operation_setting.ChannelAffinityKeySource{{Type: "gjson", Path: "prompt_cache_key"}},
	}}
	t.Cleanup(func() { *affinity = originalAffinity })
	service.InitHttpClient()

	for _, tc := range []struct {
		name       string
		retryCount *int
		seed       bool
		autoBan    bool
		responses  []int
		want       []string
	}{
		{"default retry keeps the preferred channel enabled", nil, true, true, []int{502, 200}, []string{"primary", "primary"}},
		{"configured count permits multiple retries", common.GetPointer(2), true, false, []int{502, 503, 200}, []string{"primary", "primary", "primary"}},
		{"authentication failure moves to fallback", nil, true, false, []int{401, 200}, []string{"primary", "backup"}},
		{"a cache miss uses normal fallback", nil, false, false, []int{502, 200}, []string{"primary", "backup"}},
		{"explicit zero uses normal fallback", common.GetPointer(0), true, false, []int{502, 200}, []string{"primary", "backup"}},
		{"both fallback attempts remain available", common.GetPointer(1), true, true, []int{502, 502, 502, 200}, []string{"primary", "primary", "backup", "last"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupModelListControllerTestDB(t)
			require.NoError(t, db.AutoMigrate(&model.Log{}))
			user := model.User{Username: "affinity-retry", Status: common.UserStatusEnabled, Group: "default", Role: common.RoleRootUser}
			require.NoError(t, db.Create(&user).Error)

			var mu sync.Mutex
			var attempts []string
			responses := tc.responses
			if tc.seed {
				responses = append([]int{http.StatusOK}, responses...)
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
				if i == 0 {
					channel.SetSetting(dto.ChannelSettings{AffinityRetryCount: tc.retryCount})
					if tc.autoBan {
						channel.AutoBan = common.GetPointer(1)
					}
				}
				require.NoError(t, channel.Insert())
			}

			router := gin.New()
			router.POST("/v1/chat/completions", func(c *gin.Context) {
				common.SetContextKey(c, constant.ContextKeyUserId, user.Id)
				common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
				common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
				c.Next()
			}, middleware.Distribute(), func(c *gin.Context) {
				Relay(c, types.RelayFormatOpenAI)
			})
			call := func() {
				body, err := common.Marshal(map[string]any{
					"model": modelName, "prompt_cache_key": t.Name(),
					"messages": []map[string]string{{"role": "user", "content": "test"}},
				})
				require.NoError(t, err)
				req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(body)))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			}
			if tc.seed {
				call()
			}
			call()
			mu.Lock()
			got := append([]string(nil), attempts...)
			mu.Unlock()
			if tc.seed {
				got = got[1:]
			}
			require.Equal(t, tc.want, got)
			if tc.autoBan && tc.want[len(tc.want)-1] != "primary" {
				require.Eventually(t, func() bool {
					var primary model.Channel
					return db.First(&primary, 500).Error == nil && primary.Status == common.ChannelStatusAutoDisabled
				}, time.Second, 10*time.Millisecond)
			} else {
				var primary model.Channel
				require.NoError(t, db.First(&primary, 500).Error)
				require.Equal(t, common.ChannelStatusEnabled, primary.Status)
			}
		})
	}
}
