package model

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const channelAffinityStateKey = "internal.channel_affinity_schema"

func IsRetiredChannelAffinityOption(key string) bool {
	return key == channelAffinityStateKey || strings.HasPrefix(key, "channel_affinity_setting.")
}

// The upsert takes a database write lock before any reads, including on a new database.
func lockChannelAffinityConfig(tx *gorm.DB) error {
	return tx.Clauses(clause.OnConflict{
		DoUpdates: clause.AssignmentColumns([]string{"key"}),
	}).Create(&Option{Key: channelAffinityStateKey, Value: "0"}).Error
}

func withChannelAffinityWrite(write func(*gorm.DB) error) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := lockChannelAffinityConfig(tx); err != nil {
			return err
		}
		if err := write(tx); err != nil {
			return err
		}
		return validateChannelAffinityPriorities(tx)
	})
}

func validateChannelAffinityPriorities(tx *gorm.DB) error {
	var channels []Channel
	if err := tx.Select("id", "group", "models", "priority", "setting").Find(&channels).Error; err != nil {
		return err
	}
	type route struct{ group, model string }
	priorities := make(map[route]int64)
	for _, channel := range channels {
		var setting dto.ChannelSettings
		if channel.Setting == nil || common.UnmarshalJsonStr(*channel.Setting, &setting) != nil ||
			setting.ChannelAffinity == nil || !setting.ChannelAffinity.Enabled {
			continue
		}
		for _, group := range channel.GetGroups() {
			for _, modelName := range channel.GetModels() {
				key := route{group, modelName}
				priority := channel.GetPriority()
				if existing, ok := priorities[key]; ok && existing != priority {
					return fmt.Errorf("分组 %s 的模型 %s 只能在一个优先级开启亲和（当前为 %d 和 %d）", group, modelName, existing, priority)
				}
				priorities[key] = priority
			}
		}
	}
	return nil
}

// SaveUpstreamModelSettings updates the channel model list and its routing entries together.
func (channel *Channel) SaveUpstreamModelSettings(updateModels bool) error {
	updates := map[string]interface{}{"settings": channel.OtherSettings}
	if !updateModels {
		return DB.Model(&Channel{}).Where("id = ?", channel.Id).Updates(updates).Error
	}
	updates["models"] = channel.Models
	return withChannelAffinityWrite(func(tx *gorm.DB) error {
		if err := tx.Model(&Channel{}).Where("id = ?", channel.Id).Updates(updates).Error; err != nil {
			return err
		}
		var saved Channel
		if err := tx.First(&saved, channel.Id).Error; err != nil {
			return err
		}
		return saved.UpdateAbilities(tx)
	})
}

type channelAffinityRoute struct {
	group, model string
}

type channelAffinityRouteIndex struct {
	db     *gorm.DB
	routes map[channelAffinityRoute]struct{}
}

var configuredAffinityRoutes atomic.Pointer[channelAffinityRouteIndex]
var configuredAffinityRoutesRefresh sync.Mutex

func refreshChannelAffinityRoutes() {
	configuredAffinityRoutesRefresh.Lock()
	defer configuredAffinityRoutesRefresh.Unlock()
	if DB == nil {
		return
	}
	var channels []Channel
	if err := DB.Select("group", "models", "setting").Find(&channels).Error; err != nil {
		return
	}
	index := &channelAffinityRouteIndex{db: DB, routes: make(map[channelAffinityRoute]struct{})}
	for _, channel := range channels {
		var settings dto.ChannelSettings
		if channel.Setting == nil || common.UnmarshalJsonStr(*channel.Setting, &settings) != nil ||
			settings.ChannelAffinity == nil || !settings.ChannelAffinity.Enabled {
			continue
		}
		for _, group := range channel.GetGroups() {
			for _, modelName := range channel.GetModels() {
				index.routes[channelAffinityRoute{group, modelName}] = struct{}{}
			}
		}
	}
	configuredAffinityRoutes.Store(index)
}

func GetConfiguredAffinityCandidates(group, modelName, requestPath string) ([]*Channel, error) {
	if common.MemoryCacheEnabled {
		channelSyncLock.RLock()
		defer channelSyncLock.RUnlock()

		ids := filterChannelsByRequestPathAndModel(group2model2channels[group][modelName], requestPath, modelName)
		if len(ids) == 0 {
			normalized := ratio_setting.FormatMatchingModelName(modelName)
			ids = filterChannelsByRequestPathAndModel(group2model2channels[group][normalized], requestPath, modelName)
		}
		candidates := make([]*Channel, 0, len(ids))
		for _, id := range ids {
			if channel := channelsIDM[id]; channel != nil && channel.Status == common.ChannelStatusEnabled {
				candidates = append(candidates, channel)
			}
		}
		return candidates, nil
	}
	if index := configuredAffinityRoutes.Load(); index != nil && index.db == DB {
		if _, exists := index.routes[channelAffinityRoute{group, modelName}]; !exists {
			return nil, nil
		}
	}
	var abilities []Ability
	if err := DB.Where(commonGroupCol+" = ? AND model = ? AND enabled = ?", group, modelName, true).
		Order("priority DESC, channel_id").Find(&abilities).Error; err != nil {
		return nil, err
	}
	abilities = filterAbilitiesByRequestPathAndModel(abilities, requestPath, modelName)
	if len(abilities) == 0 {
		return nil, nil
	}
	ids := make([]int, 0, len(abilities))
	for _, ability := range abilities {
		ids = append(ids, ability.ChannelId)
	}
	var candidates []*Channel
	err := DB.Where("id IN ? AND status = ?", ids, common.ChannelStatusEnabled).
		Order("priority DESC, id").Find(&candidates).Error
	return candidates, err
}
