package sqlgo

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jmoiron/sqlx"

	_ "github.com/denisenkom/go-mssqldb" //mssql
	_ "github.com/go-sql-driver/mysql"   //mysql
	_ "github.com/lib/pq"                //PostgreSQL
	_ "github.com/mattn/go-adodb"        //adodb

	//_ "github.com/mattn/go-sqlite3"      //sqlite3	//使用MSYS2错误，要使用TDM-GCC
	_ "modernc.org/sqlite" //纯go

	//_ "github.com/godror/godror"         //go Driver Oracle	//需要go_v1.15以上版本并且安装客户端
	_ "github.com/sijms/go-ora/v2" //oracle   纯golang实现，无需安装oracle客户端

	_ "kingbase.com/gokb" //人大金仓驱动
)

var (
	dbs  = make(map[string]*dbEntry)
	dbMu sync.RWMutex
)

type dbEntry struct {
	DbName        string
	DbType        string
	DbDesc        string
	SlowSqlMillis int
	Driver        string
	Db            *sqlx.DB
}

func getDbEntry(dbName string) (*dbEntry, error) {
	dbMu.RLock()
	defer dbMu.RUnlock()

	dbEn, ok := dbs[dbName]
	if !ok {
		return nil, fmt.Errorf("db %s not found", dbName)
	}
	return dbEn, nil
}

/**
 * 添加数据库配置
 * @param dbName 数据库名称
 * @param dbType 数据库类型
 * @param driver 驱动名称
 * @param connStr 连接字符串
 * @param dbOpts 数据库选项
 */
func AddDB(dbName, dbType, driver, connStr, dbDesc string, dbOpts map[string]any) error {
	if strings.TrimSpace(dbName) == "" {
		return fmt.Errorf("db name is empty")
	}

	if strings.TrimSpace(driver) == "" {
		return fmt.Errorf("db driver is empty")
	}

	if strings.TrimSpace(connStr) == "" {
		return fmt.Errorf("db connStr is empty")
	}

	db, err := sqlx.Open(driver, connStr)
	if err != nil {
		return err
	}

	if dbOpts == nil {
		dbOpts = make(map[string]any)
	}

	//选项值可能是字面量(int)或JSON解析后的值(float64), 统一安全转换, 避免类型断言panic
	if val, ok := dbOptInt(dbOpts, "maxOpenConns"); ok {
		// 设置最大打开连接数（连接池上限）
		db.SetMaxOpenConns(val)
	}

	if val, ok := dbOptInt(dbOpts, "maxIdleConns"); ok {
		// 设置空闲连接数，保留的长连接
		db.SetMaxIdleConns(val)
	}

	if val, ok := dbOptDuration(dbOpts, "connMaxLifetime"); ok {
		// 连接最大存活时间，超过会被销毁
		db.SetConnMaxLifetime(val)
	}

	if val, ok := dbOptDuration(dbOpts, "connMaxIdleTime"); ok {
		// 连接最大空闲时间，空闲太久关闭
		db.SetConnMaxIdleTime(val)
	}

	slowMillis := 0
	if val, ok := dbOptInt(dbOpts, "slowSqlMillis"); ok {
		slowMillis = val
	}

	dbMu.Lock()
	defer dbMu.Unlock()

	//同名覆盖时释放旧连接池, 避免连接泄漏
	if old, ok := dbs[dbName]; ok && old != nil && old.Db != nil {
		_ = old.Db.Close()
	}

	dbs[dbName] = &dbEntry{
		DbName:        dbName,
		DbType:        dbType,
		SlowSqlMillis: slowMillis,
		DbDesc:        dbDesc,
		Driver:        driver,
		Db:            db,
	}

	return nil
}

// dbOptInt 读取整型配置项
func dbOptInt(opts map[string]any, key string) (int, bool) {
	if opts == nil {
		return 0, false
	}

	switch val := opts[key].(type) {
	case int:
		return val, true
	case int64:
		return int(val), true
	case float64:
		return int(val), true
	}

	return 0, false
}

// dbOptDuration 读取时间配置项, 支持 time.Duration / 数字(纳秒) / 字符串
func dbOptDuration(opts map[string]any, key string) (time.Duration, bool) {
	if opts == nil {
		return 0, false
	}

	switch val := opts[key].(type) {
	case time.Duration:
		return val, true
	case int:
		return time.Duration(val), true
	case int64:
		return time.Duration(val), true
	case float64:
		return time.Duration(val), true
	case string:
		d, err := time.ParseDuration(val)
		if err != nil {
			return 0, false
		}

		return d, true
	}

	return 0, false
}

func GetDbMap() []map[string]any {
	dbMu.RLock()
	defer dbMu.RUnlock()

	dbMap := make([]map[string]any, 0, len(dbs))
	for _, dbEn := range dbs {
		dbMap = append(dbMap, map[string]any{
			"DbName": dbEn.DbName,
			"Driver": dbEn.Driver,
			"DbType": dbEn.DbType,
			"DbDesc": dbEn.DbDesc,
		})
	}

	return dbMap
}

func ClearAllDb() {
	dbMu.Lock()
	defer dbMu.Unlock()

	for key, dbEn := range dbs {
		if dbEn.Db != nil {
			_ = dbEn.Db.Close()
		}
		delete(dbs, key)
	}
}
