package model

import (
	"errors"
	"fmt"
	"reflect"
	"sort"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"gorm.io/gorm"
)

const channelPolicyProbe = "channel-health-policy"

type ChannelHealthState struct {
	ChannelID         int    `gorm:"primaryKey;autoIncrement:false"`
	Policy            string `gorm:"type:text"`
	Buckets           string `gorm:"type:text"`
	LastSampleAt      int64
	ConsecutiveErrors int
}

type channelHealthBucket struct {
	Minute   int64 `json:"minute"`
	Total    int   `json:"total"`
	Abnormal int   `json:"abnormal"`
}

func channelHealthPolicy(channel *Channel) (*dto.ChannelHealthPolicy, error) {
	if channel.Setting == nil || *channel.Setting == "" {
		return nil, nil
	}
	var settings dto.ChannelSettings
	if err := common.UnmarshalJsonStr(*channel.Setting, &settings); err != nil {
		return nil, err
	}
	return settings.HealthPolicy, nil
}

func (s *ChannelHealthState) record(policy dto.ChannelHealthPolicy, result dto.ChannelHealthResult, now int64) (string, error) {
	var buckets []channelHealthBucket
	if s.Buckets != "" {
		if err := common.UnmarshalJsonStr(s.Buckets, &buckets); err != nil {
			return "", err
		}
	}
	minute := now / 60
	cutoff := minute - int64(policy.WindowMinutes) + 1
	first := sort.Search(len(buckets), func(i int) bool { return buckets[i].Minute >= cutoff })
	buckets = buckets[first:]
	if len(buckets) == 0 || buckets[len(buckets)-1].Minute != minute {
		buckets = append(buckets, channelHealthBucket{Minute: minute})
	}
	current := &buckets[len(buckets)-1]
	current.Total++
	if result == dto.ChannelHealthNormal {
		s.ConsecutiveErrors = 0
	} else {
		if now-s.LastSampleAt >= int64(policy.WindowMinutes)*60 {
			s.ConsecutiveErrors = 0
		}
		s.ConsecutiveErrors++
		current.Abnormal++
	}
	s.LastSampleAt = now
	encoded, err := common.Marshal(buckets)
	if err != nil {
		return "", err
	}
	s.Buckets = string(encoded)

	if result == dto.ChannelHealthNormal {
		return "", nil
	}
	if policy.ConsecutiveFailures > 0 && s.ConsecutiveErrors >= policy.ConsecutiveFailures {
		return fmt.Sprintf("channel health policy: %d consecutive abnormal requests", s.ConsecutiveErrors), nil
	}
	total, abnormal := 0, 0
	for _, bucket := range buckets {
		total += bucket.Total
		abnormal += bucket.Abnormal
	}
	if policy.FailureRatePercent > 0 && total >= policy.MinSamples && int64(abnormal)*100 >= int64(total)*int64(policy.FailureRatePercent) {
		return fmt.Sprintf("channel health policy: %d of %d requests abnormal in %d minutes", abnormal, total, policy.WindowMinutes), nil
	}
	return "", nil
}

// RecordChannelHealth evaluates the current policy and changes channel
// availability in the same transaction as its counters.
func RecordChannelHealth(channelID int, expected dto.ChannelHealthPolicy, sample dto.ChannelHealthMeasurement) (string, error) {
	lock := GetChannelPollingLock(channelID)
	lock.Lock()
	defer lock.Unlock()

	var reason string
	err := DB.Transaction(func(tx *gorm.DB) error {
		var channel Channel
		if err := lockForUpdate(tx).First(&channel, channelID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if channel.Status != common.ChannelStatusEnabled || !channel.GetAutoBan() {
			return nil
		}
		policy, err := channelHealthPolicy(&channel)
		if err != nil || policy == nil || !reflect.DeepEqual(*policy, expected) {
			return err
		}
		if err := policy.Validate(); err != nil {
			return err
		}
		encodedPolicy, err := common.Marshal(policy)
		if err != nil {
			return err
		}
		state := ChannelHealthState{ChannelID: channelID}
		err = tx.First(&state, "channel_id = ?", channelID).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if state.Policy != string(encodedPolicy) {
			state = ChannelHealthState{ChannelID: channelID, Policy: string(encodedPolicy)}
		}
		reason, err = state.record(*policy, policy.Classify(sample), common.GetTimestamp())
		if err != nil {
			return err
		}
		if err := tx.Save(&state).Error; err != nil {
			return err
		}
		if reason == "" {
			return nil
		}
		if !sample.Settled {
			reason += " (last request had no upstream settlement)"
		} else {
			reason += fmt.Sprintf(" (last request: %.1fs, %.1f token/s)", sample.Elapsed.Seconds(), float64(sample.OutputTokens)/sample.Elapsed.Seconds())
		}
		if err := setChannelPolicyStatus(tx, &channel, common.ChannelStatusAutoDisabled, reason); err != nil {
			return err
		}
		delay, err := policy.RecoveryDelayBeforeRound(0)
		if err != nil {
			return err
		}
		if delay > 0 {
			return saveChannelHealthProbe(tx, channelID, channelPolicyProbe, delay)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if reason != "" {
		CacheUpdateChannelStatus(channelID, common.ChannelStatusAutoDisabled)
	}
	return reason, nil
}

func setChannelPolicyStatus(tx *gorm.DB, channel *Channel, status int, reason string) error {
	info := channel.GetOtherInfo()
	info["status_reason"] = reason
	info["status_time"] = common.GetTimestamp()
	channel.SetOtherInfo(info)
	if err := tx.Model(channel).Updates(map[string]any{"status": status, "other_info": channel.OtherInfo}).Error; err != nil {
		return err
	}
	return tx.Model(&Ability{}).Where("channel_id = ?", channel.Id).
		Update("enabled", status == common.ChannelStatusEnabled).Error
}

func RecoverChannelHealthPolicy(state *ChannelHealthProbeState, expected dto.ChannelHealthPolicy) (bool, error) {
	lock := GetChannelPollingLock(state.ChannelID)
	lock.Lock()
	defer lock.Unlock()
	recovered := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var channel Channel
		if err := lockForUpdate(tx).First(&channel, state.ChannelID).Error; err != nil {
			return err
		}
		policy, err := channelHealthPolicy(&channel)
		if err != nil || policy == nil || !reflect.DeepEqual(*policy, expected) || !channel.GetAutoBan() ||
			channel.Status != common.ChannelStatusAutoDisabled {
			return err
		}
		if delay, err := policy.RecoveryDelayBeforeRound(0); err != nil || delay == 0 {
			return err
		}
		deleted := tx.Where("id = ? AND generation = ?", state.ID, state.Generation).Delete(&ChannelHealthProbeState{})
		if deleted.Error != nil || deleted.RowsAffected == 0 {
			return deleted.Error
		}
		if err := tx.Where("channel_id = ?", state.ChannelID).Delete(&ChannelHealthState{}).Error; err != nil {
			return err
		}
		if err := setChannelPolicyStatus(tx, &channel, common.ChannelStatusEnabled, "channel health probe passed"); err != nil {
			return err
		}
		recovered = true
		return nil
	})
	if err == nil && recovered && common.MemoryCacheEnabled {
		InitChannelCache()
	}
	return recovered && err == nil, err
}

// ResetChannelHealthPolicy clears old observations when an operator changes a
// policy or manually changes availability, then schedules any newly enabled recovery.
func ResetChannelHealthPolicy(channelID int) error {
	lock := GetChannelPollingLock(channelID)
	lock.Lock()
	defer lock.Unlock()

	return DB.Transaction(func(tx *gorm.DB) error {
		var channel Channel
		if err := lockForUpdate(tx).First(&channel, channelID).Error; err != nil {
			return err
		}
		if err := tx.Where("channel_id = ?", channelID).Delete(&ChannelHealthState{}).Error; err != nil {
			return err
		}
		if err := tx.Where("channel_id = ? AND key_fingerprint = ?", channelID, channelPolicyProbe).
			Delete(&ChannelHealthProbeState{}).Error; err != nil {
			return err
		}
		policy, err := channelHealthPolicy(&channel)
		if err != nil || policy == nil || !channel.GetAutoBan() ||
			channel.Status != common.ChannelStatusAutoDisabled {
			return err
		}
		delay, err := policy.RecoveryDelayBeforeRound(0)
		if err != nil || delay == 0 {
			return err
		}
		return saveChannelHealthProbe(tx, channelID, channelPolicyProbe, delay)
	})
}
