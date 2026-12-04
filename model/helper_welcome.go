package model

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// HelperWelcome 记下哪个账号领过「用 TR助手送的钱」，每个账号一行，主键保证只送一次。
// DeviceId 是领钱时那台电脑的编号（TR助手登录时带上来的），唯一索引保证一台电脑也只送一次。
// 12-02 之前送的没有编号，存 NULL，不占唯一索引。
type HelperWelcome struct {
	UserId    int     `json:"user_id" gorm:"primaryKey;autoIncrement:false"`
	Quota     int     `json:"quota"`
	CreatedAt int64   `json:"created_at"`
	DeviceId  *string `json:"-" gorm:"type:varchar(64);uniqueIndex"`
}

// HelperDeviceBan 是被封账号用 TR助手登录过的电脑。管理员封号或删号时记下，解封时去掉；
// 这些电脑不能再用 TR助手登录别的账号，也不再送钱。
type HelperDeviceBan struct {
	DeviceId  string `json:"device_id" gorm:"primaryKey;type:varchar(64)"`
	UserId    int    `json:"user_id" gorm:"index"`
	CreatedAt int64  `json:"created_at"`
}

// HelperDeviceBanned 回这台电脑是不是被封账号用过的。没有编号的不算。
func HelperDeviceBanned(deviceId string) (bool, error) {
	if deviceId == "" {
		return false, nil
	}
	var n int64
	err := DB.Model(&HelperDeviceBan{}).Where("device_id = ?", deviceId).Count(&n).Error
	return n > 0, err
}

// BanUserHelperDevices 把这个账号用 TR助手登录过的电脑都记成封禁，回记下了几台。
// 编号从它的访问令牌和领钱记录里找；已经记过的（别的被封账号也用过）不重复记。
func BanUserHelperDevices(userId int) (int, error) {
	var devices []string
	if err := DB.Model(&UserAccessToken{}).Where("user_id = ? AND device_id <> ''", userId).Distinct().Pluck("device_id", &devices).Error; err != nil {
		return 0, err
	}
	var welcome []string
	if err := DB.Model(&HelperWelcome{}).Where("user_id = ? AND device_id IS NOT NULL AND device_id <> ''", userId).Pluck("device_id", &welcome).Error; err != nil {
		return 0, err
	}
	devices = append(devices, welcome...)
	now := common.GetTimestamp()
	added := 0
	for _, d := range devices {
		res := DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&HelperDeviceBan{DeviceId: d, UserId: userId, CreatedAt: now})
		if res.Error != nil {
			return added, res.Error
		}
		added += int(res.RowsAffected)
	}
	return added, nil
}

// UnbanUserHelperDevices 解封账号时去掉因它记下的电脑。
func UnbanUserHelperDevices(userId int) error {
	return DB.Where("user_id = ?", userId).Delete(&HelperDeviceBan{}).Error
}

// GrantHelperWelcome 给第一次用 TR助手登录的账号加一次钱，金额是后台的 checkin_setting.helper_welcome_yuan（元，0 就不送）。
// 每个账号、每台电脑都只送一次；没带电脑编号的（老版本助手、脚本）和被封账号用过的电脑不送。
// 已经领过、或者没开，回 0。小助手打开首页查签到时也会按当时那个访问令牌的电脑编号补一次。
func GrantHelperWelcome(userId int, deviceId string) (int, error) {
	yuan := operation_setting.GetCheckinSetting().HelperWelcomeYuan
	rate := operation_setting.USDExchangeRate
	if yuan <= 0 || rate <= 0 || userId <= 0 || deviceId == "" {
		return 0, nil
	}
	if banned, err := HelperDeviceBanned(deviceId); err != nil || banned {
		return 0, err
	}
	// 按元给额度（¥1 = QuotaPerUnit ÷ 汇率），和分销码一样，不跟着额度显示方式走
	quota, err := common.WalletQuotaFromDecimalStrict(decimal.NewFromInt(int64(yuan)).Mul(decimal.NewFromFloat(common.QuotaPerUnit)).Div(decimal.NewFromFloat(rate)))
	if err != nil || quota <= 0 {
		return 0, err
	}
	granted := false
	err = DB.Transaction(func(tx *gorm.DB) error {
		res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&HelperWelcome{UserId: userId, Quota: quota, CreatedAt: common.GetTimestamp(), DeviceId: &deviceId})
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		granted = true
		return tx.Model(&User{}).Where("id = ?", userId).Update("quota", gorm.Expr("quota + ?", quota)).Error
	})
	if err != nil || !granted {
		return 0, err
	}
	_ = cacheIncrUserQuota(userId, int64(quota))
	RecordLog(userId, LogTypeSystem, common.NewMessage("TR helper welcome bonus {{quota}}", map[string]any{"quota": logger.FormatQuota(quota)}))
	return quota, nil
}
