package controller

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelRecoveryRequiresEveryConfiguredProbe(t *testing.T) {
	const modelName = "test-channel-health"
	prices := ratio_setting.ModelPrice2JSONString()
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"test-channel-health":0}`))
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(prices)) })
	originalMemoryCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() { common.MemoryCacheEnabled = originalMemoryCache })
	service.InitHttpClient()

	for _, tc := range []struct {
		name        string
		secondFails bool
		formula     string
		schedule    string
	}{
		{name: "two normal results recover"},
		{name: "one normal result keeps the channel disabled", secondFails: true},
		{name: "zero backoff leaves the channel disabled without a next probe", secondFails: true, formula: "0"},
		{name: "schedule formula starts one probe and stops after it fails", secondFails: true, schedule: "failedRounds == 0 ? 1 : 0"},
		{name: "zero initial schedule leaves the channel disabled without probing", schedule: "0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupModelListControllerTestDB(t)
			require.NoError(t, db.AutoMigrate(&model.Log{}, &model.ChannelHealthState{}, &model.ChannelHealthProbeState{}))
			user := model.User{Username: "health-test", Status: common.UserStatusEnabled, Group: "default", Role: common.RoleRootUser}
			require.NoError(t, db.Create(&user).Error)

			var requests atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request dto.OpenAIResponsesRequest
				if err := common.DecodeJson(r.Body, &request); err != nil {
					http.Error(w, "invalid probe request", http.StatusBadRequest)
					return
				}
				assert.Equal(t, "/v1/responses", r.URL.Path)
				assert.Equal(t, modelName, request.Model)
				assert.JSONEq(t, `"custom recovery check"`, string(request.Input))
				w.Header().Set("Content-Type", "application/json")
				if requests.Add(1) == 2 && tc.secondFails {
					w.WriteHeader(http.StatusBadGateway)
					fmt.Fprint(w, `{"error":{"message":"test upstream failure","type":"upstream_error"}}`)
					return
				}
				fmt.Fprint(w, `{"id":"resp_probe","object":"response","created_at":1700000000,"status":"completed","model":"test-channel-health","output":[{"type":"message","id":"msg_probe","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":5,"output_tokens":2,"total_tokens":7}}`)
			}))
			t.Cleanup(upstream.Close)

			policy := dto.ChannelHealthPolicy{
				ConsecutiveFailures: 1, WindowMinutes: 10, MinSamples: 1,
				RecoveryDelaySeconds: 1, RecoveryTimeoutSeconds: 5, RecoveryChecks: 2,
				RecoveryBackoffFormula:  tc.formula,
				RecoveryScheduleFormula: tc.schedule,
			}
			if tc.schedule != "" {
				policy.RecoveryDelaySeconds = 0
			}
			channel := model.Channel{
				Name: "health-test", Key: "test", Models: modelName, Group: "default",
				Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled,
				BaseURL: common.GetPointer(upstream.URL), TestModel: common.GetPointer(modelName),
				AutoBan:          common.GetPointer(1),
				TestEndpointType: common.GetPointer(string(constant.EndpointTypeOpenAIResponse)),
				TestRequestBody:  common.GetPointer(`{"model":"ignored","input":"custom recovery check"}`),
			}
			channel.SetSetting(dto.ChannelSettings{HealthPolicy: &policy})
			require.NoError(t, channel.Insert())
			reason, err := model.RecordChannelHealth(channel.Id, policy, dto.ChannelHealthMeasurement{})
			require.NoError(t, err)
			require.NotEmpty(t, reason)
			probes, err := model.ListDueChannelPolicyProbes(common.GetTimestamp()+1, 10)
			require.NoError(t, err)
			if tc.schedule == "0" {
				assert.Empty(t, probes)
				assert.Zero(t, requests.Load())
				current, err := model.GetChannelById(channel.Id, false)
				require.NoError(t, err)
				assert.Equal(t, common.ChannelStatusAutoDisabled, current.Status)
				return
			}
			require.Len(t, probes, 1)

			result := executeChannelHealthProbe(context.Background(), probes[0], user.Id)
			assert.Equal(t, int32(2), requests.Load())
			assert.Equal(t, !tc.secondFails, result.recovered)
			assert.Equal(t, tc.secondFails, result.failed)
			stopped := tc.formula == "0" || tc.schedule != ""
			assert.Equal(t, stopped, result.exhausted)
			current, err := model.GetChannelById(channel.Id, false)
			require.NoError(t, err)
			if tc.secondFails {
				assert.Equal(t, common.ChannelStatusAutoDisabled, current.Status)
				var probe model.ChannelHealthProbeState
				require.NoError(t, db.First(&probe, probes[0].ID).Error)
				assert.Equal(t, 1, probe.ProbeAttempts)
				assert.Equal(t, 1, probe.ConsecutiveFailures)
				if stopped {
					assert.Zero(t, probe.NextProbeAt)
				} else {
					assert.Positive(t, probe.NextProbeAt)
				}
			} else {
				assert.Equal(t, common.ChannelStatusEnabled, current.Status)
			}
		})
	}
}
