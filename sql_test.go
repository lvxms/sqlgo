package sqlgo

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/axgle/mahonia"
	"github.com/lvxms/jsnx"
)

// setupTestDB 在临时目录创建 sqlite 数据库, 无需外部数据库即可跑集成测试
func setupTestDB(t *testing.T, dbName string) string {
	t.Helper()

	dsn := filepath.Join(t.TempDir(), dbName+".db")
	opts := map[string]any{"maxOpenConns": 1}

	if err := AddDB(dbName, "sqlite", "sqlite", dsn, "test", opts); err != nil {
		t.Fatalf("AddDB(%s): %v", dbName, err)
	}

	t.Cleanup(ClearAllDb)

	return dbName
}

func mustExec(t *testing.T, dbName, sqlStr string) {
	t.Helper()

	if _, _, err := ExecSQL(sqlStr, dbName, nil); err != nil {
		t.Fatalf("exec %q: %v", sqlStr, err)
	}
}

// ===========================================================================
// 插件语义
//
// plugin 是可变参数, 仅用于"可选": 不传、传 nil、传多个都不应 panic;
// 传多个时只有第一个生效, 不是插件链。
// ===========================================================================

type testPlugin struct {
	beforeN int
	afterN  int
	next    bool

	beforeErr error
	afterErr  error

	sqlIds  []string
	lastOut any
}

func (p *testPlugin) Before(sqlId, tplStr string, inArgs any) (bool, error) {
	p.beforeN++
	p.sqlIds = append(p.sqlIds, sqlId)
	return p.next, p.beforeErr
}

func (p *testPlugin) After(sqlId, tplStr string, inArgs any, outData any) (bool, error) {
	p.afterN++
	p.sqlIds = append(p.sqlIds, sqlId)
	p.lastOut = outData
	return p.next, p.afterErr
}

type pluginAPICase struct {
	name string
	call func(plugins ...*SqlPlugin) error
}

// pluginCases 覆盖所有带 plugin 可变参数的导出API
func pluginCases(dbName string) []pluginAPICase {
	return []pluginAPICase{
		{
			name: "QuerySQL",
			call: func(p ...*SqlPlugin) error {
				_, _, err := QuerySQL(`select 1 as a`, dbName, nil, p...)
				return err
			},
		},
		{
			name: "QueryFirstSQL",
			call: func(p ...*SqlPlugin) error {
				_, err := QueryFirstSQL(`select 1 as a`, dbName, nil, p...)
				return err
			},
		},
		{
			name: "ScalarSQL",
			call: func(p ...*SqlPlugin) error {
				_, err := ScalarSQL(`select count(*) from t_plugin`, dbName, nil, p...)
				return err
			},
		},
		{
			name: "ExecSQL",
			call: func(p ...*SqlPlugin) error {
				_, _, err := ExecSQL(`update t_plugin set name = name where 1=0`, dbName, nil, p...)
				return err
			},
		},
		{
			name: "SqlQuery",
			call: func(p ...*SqlPlugin) error {
				_, _, _, err := SqlQuery("q1", nil, p...)
				return err
			},
		},
		{
			name: "SqlQueryMulti",
			call: func(p ...*SqlPlugin) error {
				_, err := SqlQueryMulti("q1", nil, p...)
				return err
			},
		},
		{
			name: "SqlQueryFirst",
			call: func(p ...*SqlPlugin) error {
				_, err := SqlQueryFirst("lst", nil, p...)
				return err
			},
		},
		{
			name: "SqlScalar",
			call: func(p ...*SqlPlugin) error {
				_, err := SqlScalar("cnt", nil, p...)
				return err
			},
		},
		{
			name: "SqlExec",
			call: func(p ...*SqlPlugin) error {
				_, _, err := SqlExec("noop", nil, p...)
				return err
			},
		},
		{
			name: "SqlExecMulti",
			call: func(p ...*SqlPlugin) error {
				_, _, err := SqlExecMulti("noop", nil, p...)
				return err
			},
		},
		{
			name: "SqlExecBat",
			call: func(p ...*SqlPlugin) error {
				_, _, err := SqlExecBat([]SqlNode{{SqlId: "noop"}}, p...)
				return err
			},
		},
	}
}

// setupPluginCases 准备插件测试所需的数据库与SQL配置
func setupPluginCases(t *testing.T) []pluginAPICase {
	t.Helper()

	t.Cleanup(func() {
		UseGlobalSqlPlugin(nil)
		ClearAllSql()
	})

	//确保没有残留的全局插件
	UseGlobalSqlPlugin(nil)

	dbName := setupTestDB(t, "db_plugin")
	mustExec(t, dbName, `create table t_plugin(id integer primary key autoincrement, name text)`)
	mustExec(t, dbName, `insert into t_plugin(name) values('go')`)

	SetSQL("q1", dbName, "", "", "", "", "", `select 1 as a`, nil)
	SetSQL("lst", dbName, "", "", "", "", "", `select id, name from t_plugin`, nil)
	SetSQL("cnt", dbName, "", "", "", "", "", `select count(*) from t_plugin`, nil)
	SetSQL("noop", dbName, "", "", "", "", "", `update t_plugin set name = name where 1=0`, nil)

	return pluginCases(dbName)
}

func TestFirstPlugin(t *testing.T) {
	var p1 SqlPlugin = &testPlugin{next: true}
	var p2 SqlPlugin = &testPlugin{next: true}
	var nilIface SqlPlugin

	cases := []struct {
		name string
		in   []*SqlPlugin
		want SqlPlugin
	}{
		{"nil slice", nil, nil},
		{"empty slice", []*SqlPlugin{}, nil},
		{"nil pointer", []*SqlPlugin{nil}, nil},
		{"nil interface", []*SqlPlugin{&nilIface}, nil},
		{"one plugin", []*SqlPlugin{&p1}, p1},
		{"only first of many", []*SqlPlugin{&p1, &p2}, p1},
		{"nil first is ignored", []*SqlPlugin{nil, &p2}, nil},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := firstPlugin(c.in); got != c.want {
				t.Errorf("firstPlugin() = %v, want %v", got, c.want)
			}
		})
	}
}

// TestPluginIsOptional 所有API在不传插件 / 传 nil 插件时都能正常执行
func TestPluginIsOptional(t *testing.T) {
	cases := setupPluginCases(t)

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := c.call(); err != nil {
				t.Errorf("call without plugin: %v", err)
			}

			if err := c.call(nil); err != nil {
				t.Errorf("call with nil plugin: %v", err)
			}
		})
	}
}

// TestPluginOnlyFirstIsEffective 所有API传多个插件时, 只有第一个生效(不是插件链)
func TestPluginOnlyFirstIsEffective(t *testing.T) {
	cases := setupPluginCases(t)

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p1 := &testPlugin{next: true}
			p2 := &testPlugin{next: true}
			p3 := &testPlugin{next: true}

			var v1, v2, v3 SqlPlugin = p1, p2, p3
			if err := c.call(&v1, &v2, &v3); err != nil {
				t.Fatalf("call with 3 plugins: %v", err)
			}

			if p1.beforeN != 1 || p1.afterN != 1 {
				t.Errorf("first plugin hooks = (before %d, after %d), want (1, 1)", p1.beforeN, p1.afterN)
			}

			if p2.beforeN != 0 || p2.afterN != 0 {
				t.Errorf("second plugin hooks = (before %d, after %d), want (0, 0)", p2.beforeN, p2.afterN)
			}

			if p3.beforeN != 0 || p3.afterN != 0 {
				t.Errorf("third plugin hooks = (before %d, after %d), want (0, 0)", p3.beforeN, p3.afterN)
			}
		})
	}
}

// TestPluginHooksConsistency 所有API都应同时调用 Before 与 After, 并传入正确的 sqlId / outData
func TestPluginHooksConsistency(t *testing.T) {
	cases := setupPluginCases(t)

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := &testPlugin{next: true}
			var v SqlPlugin = p

			if err := c.call(&v); err != nil {
				t.Fatalf("call: %v", err)
			}

			if p.beforeN != 1 || p.afterN != 1 {
				t.Errorf("hooks = (before %d, after %d), want (1, 1)", p.beforeN, p.afterN)
			}

			if p.lastOut == nil {
				t.Error("After should receive outData")
			}
		})
	}
}

// TestPluginGlobalGating 全局插件的执行条件: 未传本次调用插件, 或本次调用插件返回 true
func TestPluginGlobalGating(t *testing.T) {
	cases := setupPluginCases(t)

	scenarios := []struct {
		name      string
		local     bool
		localNext bool
		wantCalls int
	}{
		{"no local plugin runs global", false, false, 1},
		{"local true runs global", true, true, 1},
		{"local false vetoes global", true, false, 0},
	}

	for _, s := range scenarios {
		t.Run(s.name, func(t *testing.T) {
			gp := &testPlugin{next: true}
			var global SqlPlugin = gp
			UseGlobalSqlPlugin(&global)

			lp := &testPlugin{next: s.localNext}
			var local SqlPlugin = lp

			for _, c := range cases {
				gp.beforeN, gp.afterN = 0, 0
				lp.beforeN, lp.afterN = 0, 0

				var err error
				if s.local {
					err = c.call(&local)
				} else {
					err = c.call()
				}

				if err != nil {
					t.Fatalf("%s: %v", c.name, err)
				}

				if gp.beforeN != s.wantCalls || gp.afterN != s.wantCalls {
					t.Errorf("%s: global hooks = (before %d, after %d), want %d",
						c.name, gp.beforeN, gp.afterN, s.wantCalls)
				}
			}
		})
	}
}

func TestPluginBeforeError(t *testing.T) {
	cases := setupPluginCases(t)

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := &testPlugin{next: true, beforeErr: fmt.Errorf("denied")}
			var v SqlPlugin = p

			err := c.call(&v)
			if err == nil {
				t.Fatal("expected error from plugin.Before")
			}

			if !strings.Contains(err.Error(), "denied") {
				t.Errorf("err = %v, want it to wrap denied", err)
			}

			if p.afterN != 0 {
				t.Error("After must not run when Before fails")
			}
		})
	}
}

func TestPluginAfterError(t *testing.T) {
	cases := setupPluginCases(t)

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := &testPlugin{next: true, afterErr: fmt.Errorf("bad output")}
			var v SqlPlugin = p

			err := c.call(&v)
			if err == nil {
				t.Fatal("expected error from plugin.After")
			}

			if !strings.Contains(err.Error(), "bad output") {
				t.Errorf("err = %v, want it to wrap bad output", err)
			}
		})
	}
}

// TestPluginSubQueryPassedThrough 子查询递归调用时, 插件会被透传
func TestPluginSubQueryPassedThrough(t *testing.T) {
	t.Cleanup(func() {
		UseGlobalSqlPlugin(nil)
		ClearAllSql()
	})

	UseGlobalSqlPlugin(nil)

	dbName := setupTestDB(t, "db_plugin_sub")
	mustExec(t, dbName, `create table dept(id int, name text)`)
	mustExec(t, dbName, `insert into dept values(1,'d1')`)
	mustExec(t, dbName, `insert into dept values(2,'d2')`)

	SetSQL("getDepts", dbName, "", "getDoctors", "depts", "", "", `select id, name from dept`, nil)
	SetSQL("getDoctors", dbName, "", "", "doctors", "", "", `select id from dept where id = {.id}`, nil)

	p := &testPlugin{next: true}
	var v SqlPlugin = p

	if _, _, _, err := SqlQuery("getDepts", map[string]any{}, &v); err != nil {
		t.Fatalf("SqlQuery: %v", err)
	}

	//父查询 1 次 + 2 行各 1 次子查询
	if p.beforeN != 3 || p.afterN != 3 {
		t.Errorf("hooks = (before %d, after %d), want (3, 3)", p.beforeN, p.afterN)
	}
}

// ===========================================================================
// 集成测试
// ===========================================================================

func TestExecSQLAndQuerySQL(t *testing.T) {
	dbName := setupTestDB(t, "db_crud")

	mustExec(t, dbName, `create table t(id integer primary key autoincrement, name text, uptime datetime)`)
	lastID, rowsAffected, err := ExecSQL(`insert into t(name,uptime) values(${.name}, {date(0)})`, dbName, map[string]any{"name": "go"})
	if err != nil {
		t.Fatalf("insert: %v", err)
	}

	if lastID != 1 || rowsAffected != 1 {
		t.Errorf("insert = (%d, %d), want (1, 1)", lastID, rowsAffected)
	}

	sqlTpl := `update t {set(., "id,name,@@uptime", "id")} where id=#{.id}`
	lastID, rowsAffected, err = ExecSQL(sqlTpl, dbName, map[string]any{"id": 1, "name": "go1.28", "uptime": "2026-12-29 23:52:00"})

	data, cnt, err := QuerySQL(`select id, name from t where name = '{.name}'`, dbName, map[string]any{"name": "go"})
	if err != nil {
		t.Fatalf("query: %v", err)
	}

	if cnt != 1 {
		t.Fatalf("cnt = %d, want 1", cnt)
	}

	if data[0]["name"] != "go" {
		t.Errorf("name = %v, want go", data[0]["name"])
	}

	first, err := QueryFirstSQL(`select id, name from t`, dbName, nil)
	if err != nil {
		t.Fatalf("query first: %v", err)
	}

	if first["name"] != "go" {
		t.Errorf("first name = %v, want go", first["name"])
	}

	num, err := ScalarSQL(`select count(*) from t`, dbName, nil)
	if err != nil {
		t.Fatalf("scalar: %v", err)
	}

	if fmt.Sprint(num) != "1" {
		t.Errorf("scalar = %v, want 1", num)
	}
}

// TestQuerySQLNamedParam 覆盖含 :name 命名参数的分支
func TestQuerySQLNamedParam(t *testing.T) {
	dbName := setupTestDB(t, "db_named")

	mustExec(t, dbName, `create table t(id integer primary key, name text)`)
	mustExec(t, dbName, `insert into t(id, name) values(1, 'go')`)

	data, cnt, err := QuerySQL(`select name from t where id = :id`, dbName, map[string]any{"id": 1})
	if err != nil {
		t.Fatalf("named query: %v", err)
	}

	if cnt != 1 || data[0]["name"] != "go" {
		t.Errorf("got cnt=%d data=%v", cnt, data)
	}
}

func TestSqlQueryAndExec(t *testing.T) {
	t.Cleanup(ClearAllSql)

	dbName := setupTestDB(t, "db_sqlid")

	SetSQL("crt", dbName, "", "", "", "", "", `create table t(id integer primary key autoincrement, name text)`, nil)
	SetSQL("ins", dbName, "", "", "", "", "", `insert into t(name) values('{.name}')`, nil)
	SetSQL("lst", dbName, "", "", "rows", "", "", `select id, name from t`, nil)
	SetSQL("cnt", dbName, "", "", "", "", "", `select count(*) from t`, nil)
	SetSQL("one", dbName, "", "", "", "", "", `select name from t where id = {.id}`, nil)

	if _, _, err := SqlExec("crt", nil); err != nil {
		t.Fatalf("crt: %v", err)
	}

	if _, _, err := SqlExec("ins", map[string]any{"name": "go"}); err != nil {
		t.Fatalf("ins: %v", err)
	}

	data, cnt, alias, err := SqlQuery("lst", nil)
	if err != nil {
		t.Fatalf("lst: %v", err)
	}

	if cnt != 1 || alias != "rows" {
		t.Fatalf("cnt = %d, alias = %q", cnt, alias)
	}

	if data[0]["name"] != "go" {
		t.Errorf("name = %v", data[0]["name"])
	}

	num, err := SqlScalar("cnt", nil)
	if err != nil {
		t.Fatalf("cnt: %v", err)
	}

	if fmt.Sprint(num) != "1" {
		t.Errorf("cnt = %v, want 1", num)
	}

	first, err := SqlQueryFirst("one", map[string]any{"id": 1})
	if err != nil {
		t.Fatalf("one: %v", err)
	}

	if first["name"] != "go" {
		t.Errorf("name = %v", first["name"])
	}
}

// TestSqlQueryWithSubIds 验证子查询递归执行与别名挂载
func TestSqlQueryWithSubIds(t *testing.T) {
	t.Cleanup(ClearAllSql)

	dbName := setupTestDB(t, "db_sub")

	mustExec(t, dbName, `create table dept(id int, name text)`)
	mustExec(t, dbName, `create table doctor(dept_id int, name text)`)
	mustExec(t, dbName, `insert into dept values(1,'d1')`)
	mustExec(t, dbName, `insert into dept values(2,'d2')`)
	mustExec(t, dbName, `insert into doctor values(1,'doc1')`)
	mustExec(t, dbName, `insert into doctor values(1,'doc2')`)

	SetSQL("getDepts", dbName, "", "getDoctors", "depts", "", "", `select id, name from dept`, nil)
	SetSQL("getDoctors", dbName, "", "", "doctors", "", "",
		`select name from doctor where dept_id = {.id}`, nil)

	data, cnt, alias, err := SqlQuery("getDepts", map[string]any{})
	if err != nil {
		t.Fatalf("SqlQuery: %v", err)
	}

	if cnt != 2 || alias != "depts" {
		t.Fatalf("cnt = %d, alias = %q", cnt, alias)
	}

	doctors, ok := data[0]["doctors"].([]map[string]any)
	if !ok {
		t.Fatalf("doctors type = %T", data[0]["doctors"])
	}

	if len(doctors) != 2 {
		t.Errorf("dept 1 doctors = %v", doctors)
	}

	empty, ok := data[1]["doctors"].([]map[string]any)
	if !ok || len(empty) != 0 {
		t.Errorf("dept 2 doctors = %v", data[1]["doctors"])
	}
}

// TestSqlQueryDoesNotMutateInput 子查询不能污染调用方传入的map
func TestSqlQueryDoesNotMutateInput(t *testing.T) {
	t.Cleanup(ClearAllSql)

	dbName := setupTestDB(t, "db_no_mutate")

	mustExec(t, dbName, `create table dept(id int, name text)`)
	mustExec(t, dbName, `insert into dept values(1,'d1')`)

	SetSQL("depts", dbName, "", "docs", "depts", "", "", `select id, name from dept`, nil)
	SetSQL("docs", dbName, "", "", "docs", "", "", `select id from dept where id = {.id}`, nil)

	inArgs := map[string]any{"keep": "me"}
	if _, _, _, err := SqlQuery("depts", inArgs); err != nil {
		t.Fatalf("SqlQuery: %v", err)
	}

	if _, leaked := inArgs["id"]; leaked {
		t.Errorf("inArgs was mutated: %v", inArgs)
	}

	if inArgs["keep"] != "me" {
		t.Errorf("inArgs lost data: %v", inArgs)
	}
}

func TestSqlExecMultiAndBat(t *testing.T) {
	t.Cleanup(ClearAllSql)

	dbName := setupTestDB(t, "db_multi")

	mustExec(t, dbName, `create table t(id integer primary key autoincrement, name text)`)

	SetSQL("ins1", dbName, "", "", "", "", "", `insert into t(name) values('{.name}')`, nil)
	SetSQL("ins2", dbName, "", "", "", "", "", `insert into t(name) values('fixed')`, nil)

	total, resultMap, err := SqlExecMulti("ins1, ins2", map[string]any{"name": "go"})
	if err != nil {
		t.Fatalf("SqlExecMulti: %v", err)
	}

	if total != 2 {
		t.Errorf("total = %d, want 2", total)
	}

	for _, id := range []string{"ins1", "ins2"} {
		if resultMap[id] == nil || resultMap[id].RowsAffected != 1 {
			t.Errorf("resultMap[%s] = %+v", id, resultMap[id])
		}
	}

	nodes := []SqlNode{
		{SqlId: "ins1", SqlArg: map[string]any{"name": "a"}},
		{SqlId: "ins2", SqlArg: nil},
		{SqlId: "   ", SqlArg: nil},
	}

	total, resultMap, err = SqlExecBat(nodes)
	if err != nil {
		t.Fatalf("SqlExecBat: %v", err)
	}

	if total != 2 {
		t.Errorf("bat total = %d, want 2", total)
	}

	if len(resultMap) != 2 {
		t.Errorf("bat resultMap = %v, want 2 entries", resultMap)
	}
}

// TestSqlExecBatRollback 任一条语句失败时, 同事务内已执行的语句必须回滚
func TestSqlExecBatRollback(t *testing.T) {
	t.Cleanup(ClearAllSql)

	dbName := setupTestDB(t, "db_rollback")

	mustExec(t, dbName, `create table t(id integer primary key autoincrement, name text)`)

	SetSQL("insOk", dbName, "", "", "", "", "", `insert into t(name) values('ok')`, nil)
	SetSQL("insBad", dbName, "", "", "", "", "", `insert into not_exist(name) values('bad')`, nil)

	total, _, err := SqlExecBat([]SqlNode{
		{SqlId: "insOk"},
		{SqlId: "insBad"},
	})
	if err == nil {
		t.Fatal("expected error for unknown table")
	}

	if total != -1 {
		t.Errorf("total = %d, want -1", total)
	}

	num, err := ScalarSQL(`select count(*) from t`, dbName, nil)
	if err != nil {
		t.Fatalf("count: %v", err)
	}

	if fmt.Sprint(num) != "0" {
		t.Errorf("rows = %v, want 0 (rollback failed)", num)
	}
}

func TestSqlQueryMulti(t *testing.T) {
	t.Cleanup(ClearAllSql)

	dbName := setupTestDB(t, "db_qmulti")

	SetSQL("q1", dbName, "", "", "first", "", "", `select 1 as a`, nil)
	SetSQL("q2", dbName, "", "", "", "", "", `select 2 as b`, nil)

	got, err := SqlQueryMulti("q1, q2", nil)
	if err != nil {
		t.Fatalf("SqlQueryMulti: %v", err)
	}

	if len(got) != 2 {
		t.Fatalf("got = %v, want 2 entries", got)
	}

	rows, ok := got["first"].([]map[string]any)
	if !ok || len(rows) != 1 || rows[0]["a"] != int64(1) {
		t.Errorf("q1 result = %v", got["first"])
	}

	rows, ok = got["q2"].([]map[string]any)
	if !ok || len(rows) != 1 || rows[0]["b"] != int64(2) {
		t.Errorf("q2 result = %v", got["q2"])
	}
}

// ===========================================================================
// 慢SQL / 行转换 / 配置校验
// ===========================================================================

func TestSlowSqlLogger(t *testing.T) {
	t.Cleanup(func() { SetSlowSqlLogger(nil) })

	var (
		gotID   string
		gotDB   string
		gotSQL  string
		gotCost int64
	)

	SetSlowSqlLogger(func(sqlId, dbName, sqlStr string, costMs int64) {
		gotID = sqlId
		gotDB = dbName
		gotSQL = sqlStr
		gotCost = costMs
	})

	dbEn := &dbEntry{DbName: "slow", SlowSqlMillis: 1}

	start, on := startSlowTimer(dbEn)
	if !on {
		t.Fatal("slow timer should be enabled when SlowSqlMillis > 0")
	}

	//模拟一条耗时 20ms 的语句
	endSlowTimer(dbEn, "getUser", "select 1", start.Add(-20*time.Millisecond), on)

	if gotID != "getUser" || gotDB != "slow" || gotSQL != "select 1" {
		t.Errorf("logger got (%q, %q, %q), want (\"getUser\", \"slow\", \"select 1\")", gotID, gotDB, gotSQL)
	}

	if gotCost < 20 {
		t.Errorf("costMs = %d, want >= 20", gotCost)
	}

	//未超过阈值不上报
	gotDB = ""
	endSlowTimer(dbEn, "getUser", "select 1", time.Now(), on)
	if gotDB != "" {
		t.Error("logger must not run below the threshold")
	}

	//未配置阈值时不启用
	if _, on := startSlowTimer(&dbEntry{DbName: "off"}); on {
		t.Error("slow timer should be disabled when SlowSqlMillis <= 0")
	}
}

// TestSlowSqlLoggerWithSqlId 有 sqlId 时传ID, 直接传模板字符串时传空字符串
func TestSlowSqlLoggerWithSqlId(t *testing.T) {
	t.Cleanup(func() {
		SetSlowSqlLogger(nil)
		ClearAllSql()
	})

	dbName := setupTestDB(t, "db_slow_id")

	dbMu.Lock()
	dbs[dbName].SlowSqlMillis = 1
	dbMu.Unlock()

	type logItem struct {
		sqlId  string
		dbName string
		sqlStr string
		costMs int64
	}

	var logs []logItem
	SetSlowSqlLogger(func(sqlId, dbName, sqlStr string, costMs int64) {
		logs = append(logs, logItem{sqlId: sqlId, dbName: dbName, sqlStr: sqlStr, costMs: costMs})
	})

	//递归CTE制造足够耗时的查询, 确保超过阈值
	slowSQL := `with recursive c(x) as (select 1 union all select x+1 from c where x < 300000) select count(*) from c`

	if _, _, err := QuerySQL(slowSQL, dbName, nil); err != nil {
		t.Fatalf("QuerySQL: %v", err)
	}

	SetSQL("slowQuery", dbName, "", "", "", "", "", slowSQL, nil)
	if _, _, _, err := SqlQuery("slowQuery", nil); err != nil {
		t.Fatalf("SqlQuery: %v", err)
	}

	if len(logs) != 2 {
		t.Fatalf("logs = %+v, want 2 entries", logs)
	}

	if logs[0].sqlId != "" || logs[0].dbName != dbName || logs[0].sqlStr != slowSQL {
		t.Errorf("QuerySQL log = %+v, want empty sqlId", logs[0])
	}

	if logs[1].sqlId != "slowQuery" || logs[1].dbName != dbName {
		t.Errorf("SqlQuery log = %+v, want sqlId slowQuery", logs[1])
	}

	if logs[0].costMs < 1 || logs[1].costMs < 1 {
		t.Errorf("costMs = (%d, %d), want >= 1", logs[0].costMs, logs[1].costMs)
	}
}

func TestConvertData(t *testing.T) {
	if got := convertData(nil, nil, nil); got != nil {
		t.Errorf("nil data = %v, want nil", got)
	}

	if got := convertData([]byte("hello"), nil, nil); got != "hello" {
		t.Errorf("[]byte = %v, want hello", got)
	}

	if got := convertData("hi", nil, nil); got != "hi" {
		t.Errorf("string = %v, want hi", got)
	}

	if got := convertData(5, nil, nil); got != 5 {
		t.Errorf("int = %v, want 5", got)
	}

	//列类型未知时, time.Time 格式化输出
	dt := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	if got := convertData(dt, nil, nil); got != "2024-01-02 03:04:05" {
		t.Errorf("time = %v", got)
	}
}

func TestConvertDataCharset(t *testing.T) {
	dec := mahonia.NewDecoder("gbk")
	if dec == nil {
		t.Skip("gbk decoder unavailable")
	}

	//GBK 编码的 "中" = 0xD6 0xD0
	got := convertData([]byte{0xD6, 0xD0}, nil, dec)
	if got != "中" {
		t.Errorf("decoded = %v, want 中", got)
	}
}

// TestConvertDataDatetimeColumn 声明为 datetime 的列会被格式化输出
func TestConvertDataDatetimeColumn(t *testing.T) {
	dbName := setupTestDB(t, "db_datetime")

	mustExec(t, dbName, `create table t(id int, ct datetime)`)
	mustExec(t, dbName, `insert into t values(1, '2024-01-02 03:04:05')`)

	data, cnt, err := QuerySQL(`select id, ct from t`, dbName, nil)
	if err != nil {
		t.Fatalf("query: %v", err)
	}

	if cnt != 1 {
		t.Fatalf("cnt = %d, want 1", cnt)
	}

	if got := fmt.Sprint(data[0]["ct"]); got != "2024-01-02 03:04:05" {
		t.Errorf("ct = %q, want 2024-01-02 03:04:05", got)
	}
}

func TestNormalizeTypeName(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"DECIMAL", "DECIMAL"},
		{"decimal(10,2)", "DECIMAL"},
		{" datetime ", "DATETIME"},
		{"varchar(20)", "VARCHAR"},
		{"", ""},
	}

	for _, c := range cases {
		if got := normalizeTypeName(c.in); got != c.want {
			t.Errorf("normalizeTypeName(%q) = %q, want %q", c.in, got, c.want)
		}
	}

	if got := declTypeName(nil); got != "" {
		t.Errorf("declTypeName(nil) = %q, want empty", got)
	}
}

func TestNewDecoder(t *testing.T) {
	if dec := newDecoder(""); dec != nil {
		t.Error("empty charset should yield no decoder")
	}

	if dec := newDecoder("  "); dec != nil {
		t.Error("blank charset should yield no decoder")
	}

	if dec := newDecoder("gbk"); dec == nil {
		t.Error("gbk should yield a decoder")
	}
}

func TestColTypeAt(t *testing.T) {
	types := []*sql.ColumnType{nil}
	if got := colTypeAt(types, 0); got != nil {
		t.Error("want nil column type")
	}

	if got := colTypeAt(types, 1); got != nil {
		t.Error("index out of range must yield nil")
	}

	if got := colTypeAt(types, -1); got != nil {
		t.Error("negative index must yield nil")
	}
}

func TestErrors(t *testing.T) {
	t.Cleanup(ClearAllSql)

	if _, _, err := QuerySQL(`select 1`, "no_such_db", nil); err == nil {
		t.Error("expected error for unknown db")
	}

	if _, _, _, err := SqlQuery("no_such_sql", nil); err == nil {
		t.Error("expected error for unknown sqlId")
	}

	if _, _, err := ExecSQL(`select 1`, "no_such_db", nil); err == nil {
		t.Error("expected error for unknown db")
	}

	dbName := setupTestDB(t, "db_err")

	if _, _, err := QuerySQL(`select * from not_exist`, dbName, nil); err == nil {
		t.Error("expected error for unknown table")
	}

	if _, _, err := QuerySQL(`select 1`, dbName, 123); err == nil {
		t.Error("expected error for unsupported args")
	}

	if _, _, err := QuerySQL(`{{ if }}`, dbName, nil); err == nil {
		t.Error("expected error for invalid template")
	}

	if _, _, err := SqlExecBat([]SqlNode{{SqlId: "no_such_sql"}}); err == nil {
		t.Error("expected error for unknown sqlId in batch")
	}
}

func TestRowsToEmptyResult(t *testing.T) {
	dbName := setupTestDB(t, "db_empty")

	mustExec(t, dbName, `create table t(id int)`)

	data, cnt, err := QuerySQL(`select id from t`, dbName, nil)
	if err != nil {
		t.Fatalf("query empty: %v", err)
	}

	if cnt != 0 || len(data) != 0 {
		t.Errorf("got cnt=%d data=%v, want empty", cnt, data)
	}
}

func TestScalarSQLNoData(t *testing.T) {
	dbName := setupTestDB(t, "db_nodata")

	mustExec(t, dbName, `create table t(id int)`)

	if _, err := ScalarSQL(`select id from t`, dbName, nil); err == nil {
		t.Error("expected error for no data")
	}
}

func TestGetEnv(t *testing.T) {
	env := GetEnv(nil)
	if env == nil || len(env) != 0 {
		t.Errorf("GetEnv(nil) = %v, want empty map", env)
	}

	env = GetEnv(&dbEntry{DbName: "db1", DbType: "mysql", Driver: "mysql"})
	if env["dbName"] != "db1" || env["dbType"] != "mysql" || env["driver"] != "mysql" {
		t.Errorf("GetEnv = %v", env)
	}
}

func TestAddDBValidation(t *testing.T) {
	cases := []struct {
		name    string
		dbName  string
		driver  string
		connStr string
	}{
		{"empty name", "", "sqlite", ":memory:"},
		{"empty driver", "x", "", ":memory:"},
		{"empty connStr", "x", "sqlite", ""},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := AddDB(c.dbName, "sqlite", c.driver, c.connStr, "", nil); err == nil {
				t.Error("expected error")
			}
		})
	}
}

func TestGetDbMapAndClearAllDb(t *testing.T) {
	t.Cleanup(ClearAllDb)

	setupTestDB(t, "db_map")

	got := GetDbMap()
	if len(got) != 1 {
		t.Fatalf("GetDbMap() = %v, want 1 entry", got)
	}

	if got[0]["DbName"] != "db_map" || got[0]["DbType"] != "sqlite" || got[0]["Driver"] != "sqlite" {
		t.Errorf("entry = %v", got[0])
	}

	ClearAllDb()
	if len(GetDbMap()) != 0 {
		t.Error("expected empty db map after ClearAllDb")
	}
}

// TestToJsnxValueHolderIsRejected 值传递会复制 jsnx.JsonHolder 内部的锁, 必须拒绝
func TestToJsnxValueHolderIsRejected(t *testing.T) {
	if _, err := toJsnx(jsnx.JsonHolder{Data: map[string]any{"a": 1}}); err == nil {
		t.Error("expected error for holder passed by value")
	}
}
