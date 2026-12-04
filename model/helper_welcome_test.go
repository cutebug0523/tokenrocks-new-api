package model

import (
	"os"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// TestHelperWelcomeDatabaseMatrix：TR助手送的钱每个账号、每台电脑只加一次（同时来几次也一样），金额按元算，设成 0 就不送；
// 没带电脑编号、或者电脑被封过的不送；封号记下他用过的电脑，解封放开。
func TestHelperWelcomeDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			dbType := common.DatabaseTypeSQLite
			conns := 1
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(":memory:")
			case "mysql":
				dsn := os.Getenv("TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("TEST_MYSQL_DSN is not configured")
				}
				driver, dbType, conns = mysql.Open(dsn), common.DatabaseTypeMySQL, 8
			case "postgres":
				dsn := os.Getenv("TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Skip("TEST_POSTGRES_DSN is not configured")
				}
				driver, dbType, conns = postgres.Open(dsn), common.DatabaseTypePostgreSQL, 8
			}
			db, err := gorm.Open(driver, &gorm.Config{NamingStrategy: schema.NamingStrategy{TablePrefix: "hw_test_"}})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(conns)

			previousDB, previousLogDB, previousMain, previousLog := DB, LOG_DB, common.MainDatabaseType(), common.LogDatabaseType()
			previousQuotaPerUnit, previousRate := common.QuotaPerUnit, operation_setting.USDExchangeRate
			setting := operation_setting.GetCheckinSetting()
			previousYuan := setting.HelperWelcomeYuan
			DB, LOG_DB = db, db
			common.SetDatabaseTypes(dbType, dbType)
			common.QuotaPerUnit, operation_setting.USDExchangeRate = 500000, 7
			t.Cleanup(func() {
				DB, LOG_DB = previousDB, previousLogDB
				common.SetDatabaseTypes(previousMain, previousLog)
				common.QuotaPerUnit, operation_setting.USDExchangeRate = previousQuotaPerUnit, previousRate
				setting.HelperWelcomeYuan = previousYuan
				assert.NoError(t, sqlDB.Close())
			})
			tables := []any{&User{}, &Log{}, &HelperWelcome{}, &HelperDeviceBan{}, &UserAccessToken{}}
			for _, table := range tables {
				require.False(t, db.Migrator().HasTable(table), "use an empty test database")
			}
			require.NoError(t, db.AutoMigrate(tables...))
			require.NoError(t, db.AutoMigrate(tables...))
			t.Cleanup(func() { assert.NoError(t, db.Migrator().DropTable(tables...)) })

			user := User{Username: "hw-user", AffCode: "hw1", Password: "unused", Status: common.UserStatusEnabled, Group: "default", Quota: 100}
			require.NoError(t, db.Create(&user).Error)

			// 没开（0 元）不送，也不占掉名额
			const pc = "pc-aaaaaaaaaaaaaaaa"
			setting.HelperWelcomeYuan = 0
			quota, err := GrantHelperWelcome(user.Id, pc)
			require.NoError(t, err)
			assert.Zero(t, quota)

			setting.HelperWelcomeYuan = 5
			quota, err = GrantHelperWelcome(user.Id, "")
			require.NoError(t, err)
			assert.Zero(t, quota, "没带电脑编号不送，也不占掉名额")

			// 12-02 之前送的没有编号（NULL），好几行也不撞唯一索引
			require.NoError(t, db.Create(&HelperWelcome{UserId: 9001, Quota: 1}).Error)
			require.NoError(t, db.Create(&HelperWelcome{UserId: 9002, Quota: 1}).Error)
			var wg sync.WaitGroup
			got := make([]int, 6)
			for i := range got {
				wg.Go(func() {
					q, err := GrantHelperWelcome(user.Id, pc)
					assert.NoError(t, err)
					got[i] = q
				})
			}
			wg.Wait()
			granted := 0
			for _, q := range got {
				if q > 0 {
					granted++
					assert.Equal(t, 357143, q) // ¥5 ÷ 7 × 500000，四舍五入
				}
			}
			assert.Equal(t, 1, granted)

			var after User
			require.NoError(t, db.First(&after, user.Id).Error)
			assert.Equal(t, 100+357143, after.Quota)
			var logs int64
			require.NoError(t, db.Model(&Log{}).Where("user_id = ? AND type = ?", user.Id, LogTypeSystem).Count(&logs).Error)
			assert.EqualValues(t, 1, logs)

			quota, err = GrantHelperWelcome(user.Id, "pc-bbbbbbbbbbbbbbbb")
			require.NoError(t, err)
			assert.Zero(t, quota, "同一个账号换台电脑也不再送")

			// 同一台电脑上的第二个账号不送，换台电脑的送
			second := User{Username: "hw-second", AffCode: "hw2", Password: "unused", Status: common.UserStatusEnabled, Group: "default"}
			require.NoError(t, db.Create(&second).Error)
			quota, err = GrantHelperWelcome(second.Id, pc)
			require.NoError(t, err)
			assert.Zero(t, quota)

			// 封号记下他登录过和领钱的电脑；被封过的电脑不再送
			require.NoError(t, db.Create(&UserAccessToken{UserId: user.Id, Name: "TokenRocks 小助手", TokenHash: "hash-ban-test", DeviceId: "pc-cccccccccccccccc"}).Error)
			require.NoError(t, db.Create(&UserAccessToken{UserId: user.Id, Name: "console", TokenHash: "hash-console"}).Error)
			added, err := BanUserHelperDevices(user.Id)
			require.NoError(t, err)
			assert.Equal(t, 2, added)
			added, err = BanUserHelperDevices(user.Id)
			require.NoError(t, err)
			assert.Zero(t, added, "封两次不重复记")
			for _, d := range []string{pc, "pc-cccccccccccccccc"} {
				banned, err := HelperDeviceBanned(d)
				require.NoError(t, err)
				assert.True(t, banned, d)
			}
			banned, err := HelperDeviceBanned("")
			require.NoError(t, err)
			assert.False(t, banned, "没有编号的不算")
			third := User{Username: "hw-third", AffCode: "hw3", Password: "unused", Status: common.UserStatusEnabled, Group: "default"}
			require.NoError(t, db.Create(&third).Error)
			quota, err = GrantHelperWelcome(third.Id, "pc-cccccccccccccccc")
			require.NoError(t, err)
			assert.Zero(t, quota, "被封账号用过的电脑不送")

			require.NoError(t, UnbanUserHelperDevices(user.Id))
			banned, err = HelperDeviceBanned("pc-cccccccccccccccc")
			require.NoError(t, err)
			assert.False(t, banned, "解封后放开")
			quota, err = GrantHelperWelcome(third.Id, "pc-cccccccccccccccc")
			require.NoError(t, err)
			assert.Equal(t, 357143, quota)
		})
	}
}
