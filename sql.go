package sqlgo

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/axgle/mahonia"
	"github.com/jmoiron/sqlx"
	"github.com/lvxms/jsnx"
)

var (
	globalPlugin *SqlPlugin
	pluginMu     sync.RWMutex //保护 globalPlugin 的并发读写

	slowLogMu  sync.RWMutex //保护 slowLogger 的并发读写
	slowLogger SlowSqlLogger
)

// SlowSqlLogger 慢SQL回调
// sqlId: SQL ID, 直接传模板字符串执行时为空字符串; dbName: 数据库名称;
// sqlStr: SQL语句; costMs: 执行耗时(毫秒)
type SlowSqlLogger func(sqlId, dbName, sqlStr string, costMs int64)

/**
 * 设置慢SQL回调
 * @param fn 回调函数, 传 nil 表示关闭慢SQL上报
 */
func SetSlowSqlLogger(fn SlowSqlLogger) {
	slowLogMu.Lock()
	defer slowLogMu.Unlock()

	slowLogger = fn
}

// SqlPlugin SQL执行插件
type SqlPlugin interface {
	Before(sqlId, tplStr string, inArgs any) (bool, error)             //验证输入参数	返回 true, 表示需要全局 SqlPlugin
	After(sqlId, tplStr string, inArgs any, outData any) (bool, error) //验证输出数据	返回 true, 表示需要全局 SqlPlugin
}

// SqlNode 批量执行的SQL节点
type SqlNode struct {
	SqlId  string
	SqlArg any
}

// ExecResult 执行结果
type ExecResult struct {
	LastInsertId int
	RowsAffected int
}

/**
 * 使用全局SQL插件
 * @param plugin SQL插件, 传 nil 表示取消
 */
func UseGlobalSqlPlugin(plugin *SqlPlugin) {
	pluginMu.Lock()
	defer pluginMu.Unlock()

	globalPlugin = plugin
}

func getGlobalPlugin() SqlPlugin {
	pluginMu.RLock()
	defer pluginMu.RUnlock()

	if globalPlugin == nil || *globalPlugin == nil {
		return nil
	}

	return *globalPlugin
}

// ===========================================================================
// 插件钩子
//
// plugin 是可变参数, 其唯一作用是让插件成为"可选参数", 并不是插件链:
// 调用方传多个插件时, 只有第一个有效。
// ===========================================================================

type pluginStage int

const (
	stageBefore pluginStage = iota //执行SQL之前
	stageAfter                     //执行SQL之后
)

// firstPlugin 只取第一个插件; 未传入、或第一个为 nil 时返回 nil
func firstPlugin(plugins []*SqlPlugin) SqlPlugin {
	if len(plugins) == 0 || plugins[0] == nil || *plugins[0] == nil {
		return nil
	}

	return *plugins[0]
}

/**
 * 执行指定阶段的插件钩子
 * @param stage 执行阶段
 * @param plugins 本次调用传入的插件(只使用第一个)
 * @param sqlId SQL ID, 直接传模板字符串时为空字符串
 * @param tplStr 模板字符串
 * @param inArgs 输入参数
 * @param outData 输出数据(After阶段有效)
 * @return 错误
 *
 * 全局插件的执行条件: 未传入本次调用插件, 或本次调用插件返回 true。
 */
func runPlugins(stage pluginStage, plugins []*SqlPlugin, sqlId, tplStr string, inArgs, outData any) error {
	var err error

	plugin := firstPlugin(plugins)

	next := true
	if plugin != nil {
		if stage == stageBefore {
			next, err = plugin.Before(sqlId, tplStr, inArgs)
		} else {
			next, err = plugin.After(sqlId, tplStr, inArgs, outData)
		}

		if err != nil {
			return err
		}
	}

	//本次调用插件返回 false, 表示不需要全局插件
	if !next {
		return nil
	}

	gp := getGlobalPlugin()
	if gp == nil {
		return nil
	}

	if stage == stageBefore {
		_, err = gp.Before(sqlId, tplStr, inArgs)
		return err
	}

	_, err = gp.After(sqlId, tplStr, inArgs, outData)
	return err
}

func pluginBefore(plugins []*SqlPlugin, sqlId, tplStr string, inArgs any) error {
	return runPlugins(stageBefore, plugins, sqlId, tplStr, inArgs, nil)
}

func pluginAfter(plugins []*SqlPlugin, sqlId, tplStr string, inArgs, outData any) error {
	return runPlugins(stageAfter, plugins, sqlId, tplStr, inArgs, outData)
}

// ===========================================================================
// SQL执行
// ===========================================================================

// isNamedSQL 判断SQL中是否包含命名参数(:xxx)
func isNamedSQL(sqlStr string) bool {
	return colonReg.MatchString(sqlStr)
}

// startSlowTimer 需要统计慢SQL时记录起始时间
func startSlowTimer(dbEn *dbEntry) (time.Time, bool) {
	if dbEn != nil && dbEn.SlowSqlMillis > 0 {
		return time.Now(), true
	}

	return time.Time{}, false
}

// endSlowTimer 超过阈值时回调慢SQL日志
// sqlId 为空字符串表示本次执行没有对应的 SQL ID(直接传模板字符串执行)
func endSlowTimer(dbEn *dbEntry, sqlId, sqlStr string, start time.Time, on bool) {
	if !on || dbEn == nil {
		return
	}

	costMs := time.Since(start).Milliseconds()
	if int(costMs) <= dbEn.SlowSqlMillis {
		return
	}

	//只在锁内拷贝函数指针, 避免在持锁状态下执行用户回调
	slowLogMu.RLock()
	fn := slowLogger
	slowLogMu.RUnlock()

	if fn != nil {
		fn(sqlId, dbEn.DbName, sqlStr, costMs)
	}
}

/**
 * 执行查询
 * @param dbEn 数据库配置
 * @param op 操作名称(用于错误信息)
 * @param sqlId SQL ID, 没有时传空字符串
 * @param sqlStr SQL语句
 * @param jsx 入参
 * @return rows
 */
func queryDb(dbEn *dbEntry, op, sqlId, sqlStr string, jsx *jsnx.JsonHolder) (*sqlx.Rows, error) {
	if dbEn == nil || dbEn.Db == nil {
		return nil, fmt.Errorf("%s: db not initialized", op)
	}

	var data any
	if jsx != nil {
		data = jsx.Data
	}

	start, on := startSlowTimer(dbEn)
	if isNamedSQL(sqlStr) {
		rows, err := dbEn.Db.NamedQuery(sqlStr, data)
		endSlowTimer(dbEn, sqlId, sqlStr, start, on)
		if err != nil {
			return nil, fmt.Errorf("%s.NamedQuery(%s) Err: %v", op, sqlStr, err)
		}

		return rows, nil
	}

	rows, err := dbEn.Db.Queryx(sqlStr)
	endSlowTimer(dbEn, sqlId, sqlStr, start, on)
	if err != nil {
		return nil, fmt.Errorf("%s.Queryx(%s) Err: %v", op, sqlStr, err)
	}

	return rows, nil
}

func queryAll(dbEn *dbEntry, op, sqlId, sqlStr string, jsx *jsnx.JsonHolder) ([]map[string]any, int, error) {
	rows, err := queryDb(dbEn, op, sqlId, sqlStr, jsx)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	return rowsTo(rows, "")
}

func queryFirst(dbEn *dbEntry, op, sqlId, sqlStr string, jsx *jsnx.JsonHolder) (map[string]any, error) {
	rows, err := queryDb(dbEn, op, sqlId, sqlStr, jsx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return firstRowTo(rows, "")
}

func queryScalar(dbEn *dbEntry, op, sqlId, sqlStr string, jsx *jsnx.JsonHolder) (any, error) {
	rows, err := queryDb(dbEn, op, sqlId, sqlStr, jsx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return firstRowColTo(rows, "")
}

/**
 * 执行非查询语句
 * @param dbEn 数据库配置
 * @param op 操作名称
 * @param sqlId SQL ID, 没有时传空字符串
 * @param sqlStr SQL语句
 * @param jsx 入参
 * @return sql.Result
 */
func execDb(dbEn *dbEntry, op, sqlId, sqlStr string, jsx *jsnx.JsonHolder) (sql.Result, error) {
	if dbEn == nil || dbEn.Db == nil {
		return nil, fmt.Errorf("%s: db not initialized", op)
	}

	var data any
	if jsx != nil {
		data = jsx.Data
	}

	start, on := startSlowTimer(dbEn)
	if isNamedSQL(sqlStr) {
		result, err := dbEn.Db.NamedExec(sqlStr, data)
		endSlowTimer(dbEn, sqlId, sqlStr, start, on)
		if err != nil {
			return nil, fmt.Errorf("%s.NamedExec(%s) Err: %v", op, sqlStr, err)
		}

		return result, nil
	}

	result, err := dbEn.Db.Exec(sqlStr)
	endSlowTimer(dbEn, sqlId, sqlStr, start, on)
	if err != nil {
		return nil, fmt.Errorf("%s.Exec(%s) Err: %v", op, sqlStr, err)
	}

	return result, nil
}

// execTx 在事务中执行非查询语句
func execTx(tx *sqlx.Tx, op, sqlStr string, jsx *jsnx.JsonHolder) (sql.Result, error) {
	if tx == nil {
		return nil, fmt.Errorf("%s: tx not initialized", op)
	}

	var data any
	if jsx != nil {
		data = jsx.Data
	}

	if isNamedSQL(sqlStr) {
		result, err := tx.NamedExec(sqlStr, data)
		if err != nil {
			return nil, fmt.Errorf("%s.NamedExec(%s) Err: %v", op, sqlStr, err)
		}

		return result, nil
	}

	result, err := tx.Exec(sqlStr)
	if err != nil {
		return nil, fmt.Errorf("%s.Exec(%s) Err: %v", op, sqlStr, err)
	}

	return result, nil
}

// execResult 提取 LastInsertId / RowsAffected
func execResult(result sql.Result) (*ExecResult, error) {
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("RowsAffected Err: %v", err)
	}

	lastInsertId, _ := result.LastInsertId()
	return &ExecResult{
		LastInsertId: int(lastInsertId),
		RowsAffected: int(rowsAffected),
	}, nil
}

// ===========================================================================
// 对外API: 直接使用模板字符串(没有 sqlId)
// ===========================================================================

/**
 * 查询SQL
 * @param tplStr 模板字符串
 * @param dbName 数据库名称
 * @param inArgs 输入参数
 * @param plugin SQL插件(可选, 多个时仅第一个有效)
 * @return 输出数据, 影响行数, 错误
 */
func QuerySQL(tplStr, dbName string, inArgs any, plugin ...*SqlPlugin) ([]map[string]any, int, error) {
	dbEn, err := getDbEntry(dbName)
	if err != nil {
		return nil, 0, err
	}

	jsx, err := toJsnx(inArgs)
	if err != nil {
		return nil, 0, err
	}

	if err = pluginBefore(plugin, "", tplStr, jsx); err != nil {
		return nil, 0, fmt.Errorf("plugin.Before(tplStr::%s) Err: %v", tplStr, err)
	}

	sqlStr, err := GetSQL(tplStr, dbName, jsx, GetEnv(dbEn))
	if err != nil {
		return nil, 0, err
	}

	data, cnt, err := queryAll(dbEn, "QuerySQL", "", sqlStr, jsx)
	if err != nil {
		return nil, 0, err
	}

	if err = pluginAfter(plugin, "", tplStr, jsx, data); err != nil {
		return nil, 0, fmt.Errorf("plugin.After(tplStr::%s) Err: %v", tplStr, err)
	}

	return data, cnt, nil
}

/**
 * 查询第一条数据
 */
func QueryFirstSQL(tplStr, dbName string, inArgs any, plugin ...*SqlPlugin) (map[string]any, error) {
	dbEn, err := getDbEntry(dbName)
	if err != nil {
		return nil, err
	}

	jsx, err := toJsnx(inArgs)
	if err != nil {
		return nil, err
	}

	if err = pluginBefore(plugin, "", tplStr, jsx); err != nil {
		return nil, fmt.Errorf("plugin.Before(tplStr::%s) Err: %v", tplStr, err)
	}

	sqlStr, err := GetSQL(tplStr, dbName, jsx, GetEnv(dbEn))
	if err != nil {
		return nil, fmt.Errorf("QueryFirstSQL.GetSQL(tplStr::%s) Err: %v", tplStr, err)
	}

	firstData, err := queryFirst(dbEn, "QueryFirstSQL", "", sqlStr, jsx)
	if err != nil {
		return nil, err
	}

	if err = pluginAfter(plugin, "", tplStr, jsx, firstData); err != nil {
		return nil, fmt.Errorf("plugin.After(tplStr::%s) Err: %v", tplStr, err)
	}

	return firstData, nil
}

/**
 * 查询第一行第一列
 */
func ScalarSQL(tplStr, dbName string, inArgs any, plugin ...*SqlPlugin) (any, error) {
	dbEn, err := getDbEntry(dbName)
	if err != nil {
		return nil, err
	}

	jsx, err := toJsnx(inArgs)
	if err != nil {
		return nil, err
	}

	if err = pluginBefore(plugin, "", tplStr, jsx); err != nil {
		return nil, fmt.Errorf("plugin.Before(tplStr::%s) Err: %v", tplStr, err)
	}

	sqlStr, err := GetSQL(tplStr, dbName, jsx, GetEnv(dbEn))
	if err != nil {
		return nil, fmt.Errorf("ScalarSQL.GetSQL(tplStr::%s) Err: %v", tplStr, err)
	}

	firstData, err := queryScalar(dbEn, "ScalarSQL", "", sqlStr, jsx)
	if err != nil {
		return nil, err
	}

	if err = pluginAfter(plugin, "", tplStr, jsx, firstData); err != nil {
		return nil, fmt.Errorf("plugin.After(tplStr::%s) Err: %v", tplStr, err)
	}

	return firstData, nil
}

/**
 * 执行SQL
 * @return 自增ID, 影响行数, 错误
 */
func ExecSQL(tplStr, dbName string, inArgs any, plugin ...*SqlPlugin) (int, int, error) {
	dbEn, err := getDbEntry(dbName)
	if err != nil {
		return -1, -1, err
	}

	jsx, err := toJsnx(inArgs)
	if err != nil {
		return -1, -1, err
	}

	if err = pluginBefore(plugin, "", tplStr, jsx); err != nil {
		return -1, -1, fmt.Errorf("plugin.Before(tplStr::%s) Err: %v", tplStr, err)
	}

	env := GetEnv(dbEn)
	sqlStr, err := GetSQL(tplStr, dbName, jsx, env)
	if err != nil {
		return -1, -1, fmt.Errorf("ExecSQL.GetSQL(tplStr::%s) Err: %v", tplStr, err)
	}

	result, err := execDb(dbEn, "ExecSQL", "", sqlStr, jsx)
	if err != nil {
		return -1, -1, err
	}

	execRet, err := execResult(result)
	if err != nil {
		return -1, -1, fmt.Errorf("ExecSQL(sqlStr::%s) %v", sqlStr, err)
	}

	if err = pluginAfter(plugin, "", tplStr, jsx, execRet); err != nil {
		return -1, -1, fmt.Errorf("plugin.After(tplStr::%s) Err: %v", tplStr, err)
	}

	return execRet.LastInsertId, execRet.RowsAffected, nil
}

// ===========================================================================
// 对外API: 使用 SQL ID
// ===========================================================================

/**
 * 根据sqlId递归查询SQL, 并返回[]map[string]any
 * @return 输出数据, 行数, 别名, 错误
 */
func SqlQuery(sqlId string, inArgs any, plugin ...*SqlPlugin) ([]map[string]any, int, string, error) {
	sqlId = strings.TrimSpace(sqlId)

	sEn, err := GetSQLEntry(sqlId)
	if err != nil {
		return nil, 0, "", err
	}

	dbEn, err := getDbEntry(sEn.DbName)
	if err != nil {
		return nil, 0, "", err
	}

	jsx, err := toJsnx(inArgs)
	if err != nil {
		return nil, 0, "", err
	}

	if err = pluginBefore(plugin, sqlId, sEn.TplStr, jsx); err != nil {
		return nil, 0, "", fmt.Errorf("plugin.Before(sqlId::%s) Err: %v", sqlId, err)
	}

	sqlStr, err := sEn.GenSQL(jsx, dbEn)
	if err != nil {
		return nil, 0, "", fmt.Errorf("GenSQL(sqlId::%s) Err: %v", sqlId, err)
	}

	data, cnt, err := queryAll(dbEn, "SqlQuery", sqlId, sqlStr, jsx)
	if err != nil {
		return nil, 0, "", err
	}

	if err = pluginAfter(plugin, sqlId, sEn.TplStr, jsx, data); err != nil {
		return nil, 0, "", fmt.Errorf("plugin.After(sqlId::%s) Err: %v", sqlId, err)
	}

	//无子查询, 直接返回数据
	if strings.TrimSpace(sEn.SubIds) == "" {
		return data, cnt, sEn.Alias, nil
	}

	if jsx == nil || jsx.Data == nil {
		return nil, 0, "", fmt.Errorf("(sqlId::%s) inArgs.Data is nil", sqlId)
	}

	argsMap, ok := jsx.Data.(map[string]any)
	if !ok {
		return nil, 0, "", fmt.Errorf("(sqlId::%s) inArgs is not map[string]any", sqlId)
	}

	subIds := strings.Split(sEn.SubIds, ",")
	for i := 0; i < cnt; i++ {
		//每行使用独立副本, 避免污染调用方传入的map, 同时隔离行与行之间的数据
		rowArgs := deepCopyMap(argsMap)
		for key, val := range data[i] {
			rowArgs[key] = val
		}

		for _, subId := range subIds {
			subId = strings.TrimSpace(subId)
			if subId == "" {
				continue
			}

			subData, _, subAlias, err := SqlQuery(subId, rowArgs, plugin...)
			if err != nil {
				return nil, 0, "", err
			}

			data[i][iifx(subId, subAlias)] = subData
		}
	}

	return data, cnt, sEn.Alias, nil
}

/**
 * 查询多个SQL的结果集
 */
func SqlQueryMulti(sqlIds string, inArgs any, plugin ...*SqlPlugin) (map[string]any, error) {
	resultMap := make(map[string]any)

	for _, sqlIdStr := range strings.Split(sqlIds, ",") {
		sqlId := strings.TrimSpace(sqlIdStr)
		if sqlId == "" {
			continue
		}

		dataRows, _, alias, err := SqlQuery(sqlId, inArgs, plugin...)
		if err != nil {
			return nil, err
		}

		resultMap[iif(alias, sqlId)] = dataRows
	}

	return resultMap, nil
}

/**
 * 查询第一条数据
 */
func SqlQueryFirst(sqlId string, inArgs any, plugin ...*SqlPlugin) (map[string]any, error) {
	sqlId = strings.TrimSpace(sqlId)

	sEn, err := GetSQLEntry(sqlId)
	if err != nil {
		return nil, err
	}

	dbEn, err := getDbEntry(sEn.DbName)
	if err != nil {
		return nil, err
	}

	jsx, err := toJsnx(inArgs)
	if err != nil {
		return nil, err
	}

	if err = pluginBefore(plugin, sqlId, sEn.TplStr, jsx); err != nil {
		return nil, fmt.Errorf("plugin.Before(sqlId::%s) Err: %v", sqlId, err)
	}

	sqlStr, err := sEn.GenSQL(jsx, dbEn)
	if err != nil {
		return nil, fmt.Errorf("SqlQueryFirst.GenSQL(sqlId::%s) Err: %v", sqlId, err)
	}

	firstData, err := queryFirst(dbEn, "SqlQueryFirst", sqlId, sqlStr, jsx)
	if err != nil {
		return nil, err
	}

	if err = pluginAfter(plugin, sqlId, sEn.TplStr, jsx, firstData); err != nil {
		return nil, fmt.Errorf("plugin.After(sqlId::%s) Err: %v", sqlId, err)
	}

	return firstData, nil
}

/**
 * 查询第一行第一列
 */
func SqlScalar(sqlId string, inArgs any, plugin ...*SqlPlugin) (any, error) {
	sqlId = strings.TrimSpace(sqlId)

	sEn, err := GetSQLEntry(sqlId)
	if err != nil {
		return nil, err
	}

	dbEn, err := getDbEntry(sEn.DbName)
	if err != nil {
		return nil, err
	}

	jsx, err := toJsnx(inArgs)
	if err != nil {
		return nil, err
	}

	if err = pluginBefore(plugin, sqlId, sEn.TplStr, jsx); err != nil {
		return nil, fmt.Errorf("plugin.Before(sqlId::%s) Err: %v", sqlId, err)
	}

	sqlStr, err := sEn.GenSQL(jsx, dbEn)
	if err != nil {
		return nil, fmt.Errorf("SqlScalar.GenSQL(sqlId::%s) Err: %v", sqlId, err)
	}

	firstData, err := queryScalar(dbEn, "SqlScalar", sqlId, sqlStr, jsx)
	if err != nil {
		return nil, err
	}

	if err = pluginAfter(plugin, sqlId, sEn.TplStr, jsx, firstData); err != nil {
		return nil, fmt.Errorf("plugin.After(sqlId::%s) Err: %v", sqlId, err)
	}

	return firstData, nil
}

/**
 * 执行SQL
 * @return 自增ID, 影响行数, 错误
 */
func SqlExec(sqlId string, inArgs any, plugin ...*SqlPlugin) (int, int, error) {
	sqlId = strings.TrimSpace(sqlId)

	sEn, err := GetSQLEntry(sqlId)
	if err != nil {
		return -1, -1, err
	}

	dbEn, err := getDbEntry(sEn.DbName)
	if err != nil {
		return -1, -1, err
	}

	jsx, err := toJsnx(inArgs)
	if err != nil {
		return -1, -1, err
	}

	if err = pluginBefore(plugin, sqlId, sEn.TplStr, jsx); err != nil {
		return -1, -1, fmt.Errorf("plugin.Before(sqlId::%s) Err: %v", sqlId, err)
	}

	sqlStr, err := sEn.GenSQL(jsx, dbEn)
	if err != nil {
		return -1, -1, fmt.Errorf("SqlExec.GenSQL(sqlId::%s) Err: %v", sqlId, err)
	}

	result, err := execDb(dbEn, "SqlExec", sqlId, sqlStr, jsx)
	if err != nil {
		return -1, -1, err
	}

	execRet, err := execResult(result)
	if err != nil {
		return -1, -1, fmt.Errorf("SqlExec(sqlId::%s) %v", sqlId, err)
	}

	if err = pluginAfter(plugin, sqlId, sEn.TplStr, jsx, execRet); err != nil {
		return -1, -1, fmt.Errorf("plugin.After(sqlId::%s) Err: %v", sqlId, err)
	}

	return execRet.LastInsertId, execRet.RowsAffected, nil
}

/**
 * 在一个事务中顺序执行多个SQL(同一个入参)
 * @param sqlIds 多个SQL ID, 以逗号分隔
 * @return 总影响行数, 每个SQL的执行结果, 错误
 */
func SqlExecMulti(sqlIds string, inArgs any, plugin ...*SqlPlugin) (int, map[string]*ExecResult, error) {
	nodes := make([]SqlNode, 0)
	for _, sqlIdStr := range strings.Split(sqlIds, ",") {
		sqlId := strings.TrimSpace(sqlIdStr)
		if sqlId == "" {
			continue
		}

		nodes = append(nodes, SqlNode{SqlId: sqlId, SqlArg: inArgs})
	}

	return SqlExecBat(nodes, plugin...)
}

/**
 * 批量执行SQL, 按数据库维度各开启一个事务
 * @return 总影响行数, 每个SQL的执行结果, 错误
 */
func SqlExecBat(nodes []SqlNode, plugin ...*SqlPlugin) (int, map[string]*ExecResult, error) {
	var (
		dbEnMap = make(map[string]*dbEntry)
		txMap   = make(map[string]*sqlx.Tx)
		sEnArr  = make([]*sqlEntry, 0, len(nodes))
		jsxMap  = make(map[string]*jsnx.JsonHolder)
		total   int
	)

	resultMap := make(map[string]*ExecResult)

	//解析节点并开启事务
	for _, sqlNode := range nodes {
		sqlId := strings.TrimSpace(sqlNode.SqlId)
		if sqlId == "" {
			continue
		}

		jsx, err := toJsnx(sqlNode.SqlArg)
		if err != nil {
			rollbackTrans(txMap)
			return -1, nil, err
		}

		jsxMap[sqlId] = jsx

		sEn, err := GetSQLEntry(sqlId)
		if err != nil {
			rollbackTrans(txMap)
			return -1, nil, err
		}

		sEnArr = append(sEnArr, sEn)

		if _, ok := txMap[sEn.DbName]; ok {
			//同一数据库共用一个事务
			continue
		}

		dbEn, err := getDbEntry(sEn.DbName)
		if err != nil {
			rollbackTrans(txMap)
			return -1, nil, err
		}

		tx, err := dbEn.Db.Beginx()
		if err != nil {
			rollbackTrans(txMap)
			return -1, nil, fmt.Errorf("Beginx(dbName::%s) Err: %v", sEn.DbName, err)
		}

		txMap[sEn.DbName] = tx
		dbEnMap[sEn.DbName] = dbEn
	}

	//按节点顺序执行
	for _, sEn := range sEnArr {
		sqlId := strings.TrimSpace(sEn.SqlId)
		dbEn := dbEnMap[sEn.DbName]
		tx := txMap[sEn.DbName]
		jsx := jsxMap[sqlId]

		if err := pluginBefore(plugin, sqlId, sEn.TplStr, jsx); err != nil {
			rollbackTrans(txMap)
			return -1, nil, fmt.Errorf("plugin.Before(sqlId::%s) Err: %v", sqlId, err)
		}

		sqlStr, err := sEn.GenSQL(jsx, dbEn)
		if err != nil {
			rollbackTrans(txMap)
			return -1, nil, fmt.Errorf("GenSQL(sqlId::%s) Err: %v", sqlId, err)
		}

		start, on := startSlowTimer(dbEn)
		result, err := execTx(tx, "SqlExecBat", sqlStr, jsx)
		endSlowTimer(dbEn, sqlId, sqlStr, start, on)
		if err != nil {
			rollbackTrans(txMap)
			return -1, nil, err
		}

		execRet, err := execResult(result)
		if err != nil {
			rollbackTrans(txMap)
			return -1, nil, fmt.Errorf("RowsAffected(sqlId::%s) Err: %v", sqlId, err)
		}

		if err = pluginAfter(plugin, sqlId, sEn.TplStr, jsx, execRet); err != nil {
			rollbackTrans(txMap)
			return -1, nil, fmt.Errorf("plugin.After(sqlId::%s) Err: %v", sqlId, err)
		}

		resultMap[sqlId] = execRet
		total += execRet.RowsAffected
	}

	//提交失败时回滚, 避免把提交错误吞掉
	if err := commitTrans(txMap); err != nil {
		rollbackTrans(txMap)
		return -1, resultMap, err
	}

	return total, resultMap, nil
}

// ===========================================================================
// 环境变量 / 事务
// ===========================================================================

/**
 * 获取环境变量(供模板使用)
 */
func GetEnv(dbEn *dbEntry) map[string]any {
	if dbEn == nil {
		return map[string]any{}
	}

	return map[string]any{
		"dbName": dbEn.DbName,
		"dbType": dbEn.DbType,
		"driver": dbEn.Driver,
	}
}

/**
 * 提交多事务
 * @return 错误(汇总所有提交失败)
 */
func commitTrans(txMap map[string]*sqlx.Tx) error {
	var errs []error
	for _, tx := range txMap {
		if err := tx.Commit(); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

/**
 * 回滚多事务
 * @return 错误(汇总所有回滚失败)
 */
func rollbackTrans(txMap map[string]*sqlx.Tx) error {
	var errs []error
	for _, tx := range txMap {
		if err := tx.Rollback(); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

// ===========================================================================
// 行数据转换
// ===========================================================================

// newDecoder 按字符集创建解码器, 空字符集表示不解码
func newDecoder(charset string) mahonia.Decoder {
	if strings.TrimSpace(charset) == "" {
		return nil
	}

	return mahonia.NewDecoder(charset)
}

// normalizeTypeName 归一化列类型: 去掉精度/标度后缀并转大写
// 例如 "decimal(10,2)" -> "DECIMAL", "datetime" -> "DATETIME"
func normalizeTypeName(name string) string {
	name = strings.TrimSpace(name)
	if idx := strings.IndexByte(name, '('); idx >= 0 {
		name = name[:idx]
	}

	return strings.ToUpper(strings.TrimSpace(name))
}

// declTypeName 读取列类型并归一化
func declTypeName(colType *sql.ColumnType) string {
	if colType == nil {
		return ""
	}

	return normalizeTypeName(colType.DatabaseTypeName())
}

// colTypeAt 安全获取列类型, 避免驱动返回的列类型数量不一致时越界
func colTypeAt(colTypes []*sql.ColumnType, idx int) *sql.ColumnType {
	if idx < 0 || idx >= len(colTypes) {
		return nil
	}

	return colTypes[idx]
}

// decodeString 字符串/字节切片按字符集解码
func decodeString(data any, decoder mahonia.Decoder) any {
	if decoder == nil {
		if bs, ok := data.([]byte); ok {
			return string(bs)
		}

		return data
	}

	switch val := data.(type) {
	case string:
		return decoder.ConvertString(val)
	case []byte:
		return decoder.ConvertString(string(val))
	}

	return data
}

/**
 * 转换单元格数据(字符串按字符集解码, DECIMAL/NUMBER 转数值)
 */
func convertData(data any, colType *sql.ColumnType, decoder mahonia.Decoder) any {
	if data == nil {
		return nil
	}

	typeName := declTypeName(colType)
	if typeName == "" {
		if vt, ok := data.(time.Time); ok {
			return vt.Format("2006-01-02 15:04:05")
		}

		return decodeString(data, decoder)
	}

	switch typeName {
	case "DECIMAL", "NUMERIC", "NUMBER":
		var tval string
		switch val := data.(type) {
		case []byte:
			tval = string(val)
		case string:
			tval = val
		default:
			return data
		}

		_, scale, _ := colType.DecimalSize()
		if scale > 0 {
			fVal, err := strconv.ParseFloat(tval, 64)
			if err != nil {
				return tval
			}

			return fVal
		}

		iVal, err := strconv.ParseInt(tval, 10, 64)
		if err != nil {
			return tval
		}

		return iVal

	case "DATETIME":
		if vt, ok := data.(time.Time); ok {
			return vt.Format("2006-01-02 15:04:05")
		}

		return data

	case "VARCHAR", "NVARCHAR", "TEXT":
		return decodeString(data, decoder)
	}

	return data
}

/**
 * 行转换
 */
func rowsTo(rows *sqlx.Rows, charset string) ([]map[string]any, int, error) {
	decoder := newDecoder(charset)

	cols, err := rows.Columns()
	if err != nil {
		return nil, 0, err
	}

	colTypes, _ := rows.ColumnTypes()
	colCnt := len(cols)
	resultSet := make([]map[string]any, 0)
	rowCnt := 0

	for rows.Next() {
		rowData := make([]any, colCnt)
		rowDataPtr := make([]any, colCnt)
		for i := 0; i < colCnt; i++ {
			rowDataPtr[i] = &rowData[i]
		}

		if err = rows.Scan(rowDataPtr...); err != nil {
			return nil, 0, err
		}

		rowCnt++

		entry := make(map[string]any, colCnt)
		for i, col := range cols {
			entry[col] = convertData(rowData[i], colTypeAt(colTypes, i), decoder)
		}

		resultSet = append(resultSet, entry)
	}

	if err = rows.Err(); err != nil {
		return nil, 0, err
	}

	return resultSet, rowCnt, nil
}

// 第一行数据进行转换
func firstRowTo(rows *sqlx.Rows, charset string) (map[string]any, error) {
	decoder := newDecoder(charset)

	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}

	colTypes, _ := rows.ColumnTypes()
	colCnt := len(cols)

	if !rows.Next() {
		if err = rows.Err(); err != nil {
			return nil, err
		}

		return nil, fmt.Errorf("no data")
	}

	rowData := make([]any, colCnt)
	rowDataPtr := make([]any, colCnt)
	for i := 0; i < colCnt; i++ {
		rowDataPtr[i] = &rowData[i]
	}

	if err = rows.Scan(rowDataPtr...); err != nil {
		return nil, err
	}

	entry := make(map[string]any, colCnt)
	for i, col := range cols {
		entry[col] = convertData(rowData[i], colTypeAt(colTypes, i), decoder)
	}

	if err = rows.Err(); err != nil {
		return nil, err
	}

	return entry, nil
}

// 第一行第一列转换
func firstRowColTo(rows *sqlx.Rows, charset string) (any, error) {
	decoder := newDecoder(charset)

	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}

	colTypes, _ := rows.ColumnTypes()
	colCnt := len(cols)
	if colCnt == 0 {
		return nil, fmt.Errorf("no columns")
	}

	if !rows.Next() {
		if err = rows.Err(); err != nil {
			return nil, err
		}

		return nil, fmt.Errorf("no data")
	}

	rowData := make([]any, colCnt)
	rowDataPtr := make([]any, colCnt)
	for i := 0; i < colCnt; i++ {
		rowDataPtr[i] = &rowData[i]
	}

	if err = rows.Scan(rowDataPtr...); err != nil {
		return nil, err
	}

	if err = rows.Err(); err != nil {
		return nil, err
	}

	return convertData(rowData[0], colTypeAt(colTypes, 0), decoder), nil
}
