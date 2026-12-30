package sqlgo

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lvxms/jsnx"
)

func TestToJsnx(t *testing.T) {
	t.Run("nil returns empty holder", func(t *testing.T) {
		jsx, err := toJsnx(nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}

		if jsx == nil || jsx.Data != nil {
			t.Errorf("holder = %+v, want empty", jsx)
		}
	})

	t.Run("json string", func(t *testing.T) {
		jsx, err := toJsnx(`{"x":1}`)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}

		m, ok := jsx.Data.(map[string]any)
		if !ok {
			t.Fatalf("Data type = %T, want map[string]any", jsx.Data)
		}

		if m["x"] != float64(1) {
			t.Errorf("x = %v, want 1", m["x"])
		}
	})

	t.Run("invalid json string", func(t *testing.T) {
		if _, err := toJsnx(`{x`); err == nil {
			t.Error("expected error for invalid json")
		}
	})

	t.Run("holder pointer is reused", func(t *testing.T) {
		in := &jsnx.JsonHolder{Data: map[string]any{"a": 1}}
		jsx, err := toJsnx(in)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}

		if jsx != in {
			t.Error("holder pointer should be returned as-is")
		}
	})

	t.Run("map node", func(t *testing.T) {
		jsx, err := toJsnx(map[string]any{"a": 1})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}

		if jsx.Data.(map[string]any)["a"] != 1 {
			t.Errorf("Data = %v", jsx.Data)
		}
	})

	t.Run("array map node", func(t *testing.T) {
		jsx, err := toJsnx([]map[string]any{{"a": 1}})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}

		if len(jsx.Data.([]map[string]any)) != 1 {
			t.Errorf("Data = %v", jsx.Data)
		}
	})

	t.Run("unsupported type", func(t *testing.T) {
		if _, err := toJsnx(123); err == nil {
			t.Error("expected error for unsupported type")
		}
	})
}

func TestToString(t *testing.T) {
	okCases := []struct {
		name string
		in   any
		want string
	}{
		{"bytes", []byte("abc"), "abc"},
		{"string", "abc", "abc"},
		{"int", 12, "12"},
		{"int32", int32(12), "12"},
		{"int64", int64(12), "12"},
		{"float32", float32(1.5), "1.5"},
		{"float64", 1.5, "1.5"},
		{"time", time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC), "2024-01-02 03:04:05"},
	}

	for _, c := range okCases {
		t.Run(c.name, func(t *testing.T) {
			got, err := toString(c.in)
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}

			if got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}

	t.Run("nil", func(t *testing.T) {
		if _, err := toString(nil); err == nil {
			t.Error("expected error for nil")
		}
	})

	t.Run("complex data", func(t *testing.T) {
		if _, err := toString([]string{"a"}); err == nil {
			t.Error("expected error for complex data")
		}
	})
}

func TestSetSQLAndGetSQLEntry(t *testing.T) {
	t.Cleanup(ClearAllSql)

	SetSQL("getUser", "test", "f.xml", "", "user", "ext", "获取用户",
		"select * from users where id = {.id}", map[string]string{"fn1": "return 1;"})

	sEn, err := GetSQLEntry("getUser")
	if err != nil {
		t.Fatalf("GetSQLEntry: %v", err)
	}

	if sEn.DbName != "test" || sEn.Alias != "user" || sEn.Ext != "ext" || sEn.Desc != "获取用户" {
		t.Errorf("entry = %+v", sEn)
	}

	if sEn.TplStr != "select * from users where id = {.id}" {
		t.Errorf("TplStr = %q", sEn.TplStr)
	}

	if sEn.JsFns["fn1"] != "return 1;" {
		t.Errorf("JsFns = %v", sEn.JsFns)
	}
}

func TestSetSQLTrimAndOverwrite(t *testing.T) {
	t.Cleanup(ClearAllSql)

	SetSQL("  getUser  ", "  test  ", "", "", "", "", "", "select 1", nil)

	sEn, err := GetSQLEntry("getUser")
	if err != nil {
		t.Fatalf("GetSQLEntry after trim: %v", err)
	}

	if sEn.DbName != "test" {
		t.Errorf("DbName = %q, want test", sEn.DbName)
	}

	SetSQL("getUser", "test", "", "", "user", "", "", "select 2", nil)

	sEn, err = GetSQLEntry("getUser")
	if err != nil {
		t.Fatalf("GetSQLEntry: %v", err)
	}

	if sEn.TplStr != "select 2" || sEn.Alias != "user" {
		t.Errorf("entry = %+v", sEn)
	}

	if len(sqlMap) != 1 {
		t.Errorf("sqlMap size = %d, want 1", len(sqlMap))
	}
}

func TestGetSQLEntryNotFound(t *testing.T) {
	t.Cleanup(ClearAllSql)

	if _, err := GetSQLEntry("nope"); err == nil {
		t.Error("expected error for unknown sqlId")
	}
}

func TestXmlFileEntryCRUD(t *testing.T) {
	t.Cleanup(func() {
		fMu.Lock()
		defer fMu.Unlock()

		for key := range fileMap {
			delete(fileMap, key)
		}
	})

	name := filepath.Join(t.TempDir(), "cfg.xml")
	now := time.Now()

	if err := AddXmlFileInfo(name, "js/path", now, map[string]any{"env": "dev"}); err != nil {
		t.Fatalf("AddXmlFileInfo: %v", err)
	}

	fEn, err := GetXmlFileEntry(name)
	if err != nil {
		t.Fatalf("GetXmlFileEntry: %v", err)
	}

	if fEn.JsPath != "js/path" || fEn.Props["env"] != "dev" || !fEn.ModTime.Equal(now) {
		t.Errorf("file entry = %+v", fEn)
	}

	if err = AddXmlFileInfo(name, "other", now, nil); err == nil {
		t.Error("expected error when adding the same file twice")
	}

	SetXmlFileInfo(name, "new/path", now.Add(time.Second), map[string]any{"env": "prod"})

	fEn, err = GetXmlFileEntry(name)
	if err != nil {
		t.Fatalf("GetXmlFileEntry: %v", err)
	}

	if fEn.JsPath != "new/path" || fEn.Props["env"] != "prod" {
		t.Errorf("file entry after set = %+v", fEn)
	}

	if _, ok := GetRegFileEntry(name); !ok {
		t.Error("file should be registered")
	}

	if _, err = GetXmlFileEntry("missing.xml"); err == nil {
		t.Error("expected error for unknown file")
	}
}

func TestCfgSqlTplStrFallback(t *testing.T) {
	cases := []struct {
		name string
		in   CfgSql
		want string
	}{
		{"tpl first", CfgSql{Value: "v", Text: "text", Tpl: CfgSqlTpl{TplStr: "tpl"}}, "tpl"},
		{"text when no tpl and no jsfn", CfgSql{Value: "v", Text: " text "}, "text"},
		{"value when no tpl, no text", CfgSql{Value: " v "}, "v"},
		{"value when jsfns exist", CfgSql{Value: " v ", Text: "text", JsFns: CfgJsFns{JsFnArry: []CfgJsFn{{FnName: "f"}}}}, "v"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.in.GetTplStr(); got != c.want {
				t.Errorf("GetTplStr() = %q, want %q", got, c.want)
			}
		})
	}
}

func TestCfgSqlGetSubIds(t *testing.T) {
	if got := (CfgSql{SubIds: " a , b "}).GetSubIds(); got != "a , b" {
		t.Errorf("GetSubIds() = %q", got)
	}

	if got := (CfgSql{ChildId: " c "}).GetSubIds(); got != "c" {
		t.Errorf("GetSubIds() = %q", got)
	}
}

func TestCfgProps(t *testing.T) {
	fns := CfgJsFns{JsFnArry: []CfgJsFn{
		{FnName: " f1 ", FnBody: " return 1; "},
		{FnName: "f2", FnBody: "return 2;"},
	}}

	m := fns.ToMap()
	if m["f1"] != "return 1;" || m["f2"] != "return 2;" {
		t.Errorf("ToMap() = %v", m)
	}

	if got := (CfgProp{Value: " v ", Text: "t"}).GetPropValue(); got != "t" {
		t.Errorf("GetPropValue() = %q", got)
	}

	if got := (CfgProp{Value: " v "}).GetPropValue(); got != "v" {
		t.Errorf("GetPropValue() = %q", got)
	}
}

func TestSqlXmlFiles(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	keep := filepath.Join(dir, "keep.xml")
	keepSub := filepath.Join(sub, "sub.xml")
	files := map[string]string{
		keep:                                  "<sqls/>",
		keepSub:                               "<sqls/>",
		filepath.Join(dir, "old.xml.bak.xml"): "<sqls/>",
		filepath.Join(dir, "notes.txt"):       "x",
	}

	for path, data := range files {
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}

	got, err := sqlXmlFiles(dir)
	if err != nil {
		t.Fatalf("sqlXmlFiles: %v", err)
	}

	if len(got) != 2 {
		t.Fatalf("files = %v, want 2 entries", got)
	}

	want := map[string]bool{keep: true, keepSub: true}
	for _, f := range got {
		if !want[f] {
			t.Errorf("unexpected file %q", f)
		}
	}
}

func TestReadXmlFileInfo(t *testing.T) {
	t.Cleanup(func() {
		ClearAllSql()
		SetHotUpdate("")
	})

	dir := t.TempDir()
	path := filepath.Join(dir, "sqls.xml")

	first := `<sqls jspath="js/first">
	<props>
		<prop name="logo" value="go"/>
	</props>
	<sql id="getUser" dbname="db1" alias="user" ext="e1" desc="获取用户" childid="getOrders">
		<tpl>select * from users where id = {.id}</tpl>
		<jsfns>
			<jsfn name="fn1">return 1;</jsfn>
		</jsfns>
	</sql>
</sqls>`

	if err := os.WriteFile(path, []byte(first), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	modTime := time.Now()
	if err := readXmlFileInfo(path, modTime); err != nil {
		t.Fatalf("readXmlFileInfo: %v", err)
	}

	fEn, err := GetXmlFileEntry(path)
	if err != nil {
		t.Fatalf("GetXmlFileEntry: %v", err)
	}

	if fEn.JsPath != "js/first" || fEn.Props["logo"] != "go" {
		t.Errorf("file entry = %+v", fEn)
	}

	sEn, err := GetSQLEntry("getUser")
	if err != nil {
		t.Fatalf("GetSQLEntry: %v", err)
	}

	if sEn.DbName != "db1" || sEn.Alias != "user" || sEn.Ext != "e1" || sEn.Desc != "获取用户" {
		t.Errorf("sql entry = %+v", sEn)
	}

	//childid 属性会被转换到 SubIds 字段
	if sEn.SubIds != "getOrders" {
		t.Errorf("SubIds = %q, want getOrders", sEn.SubIds)
	}

	//重新加载一个不含 getUser 的文件, 旧SQL必须被清理(按 FileName 判断)
	second := `<sqls jspath="js/second">
	<props/>
	<sql id="getDept" dbname="db1">
		<tpl>select * from depts</tpl>
	</sql>
</sqls>`

	if err = os.WriteFile(path, []byte(second), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	if err = readXmlFileInfo(path, modTime.Add(time.Second)); err != nil {
		t.Fatalf("readXmlFileInfo reload: %v", err)
	}

	if _, err = GetSQLEntry("getUser"); err == nil {
		t.Error("expected getUser to be removed after reload")
	}

	if _, err = GetSQLEntry("getDept"); err != nil {
		t.Errorf("getDept should exist after reload: %v", err)
	}

	fEn, err = GetXmlFileEntry(path)
	if err != nil {
		t.Fatalf("GetXmlFileEntry: %v", err)
	}

	if fEn.JsPath != "js/second" {
		t.Errorf("JsPath = %q, want js/second", fEn.JsPath)
	}
}

func TestSetScanXmlDirAndHotUpdate(t *testing.T) {
	t.Cleanup(func() {
		SetHotUpdate("")
		ClearAllSql()
	})

	dir := t.TempDir()
	path := filepath.Join(dir, "cfg.xml")
	xml := `<sqls><sql id="hot1" dbname="db1"><tpl>select 1</tpl></sql></sqls>`

	if err := os.WriteFile(path, []byte(xml), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	if err := SetScanXmlDir(dir, "1h"); err != nil {
		t.Fatalf("SetScanXmlDir: %v", err)
	}

	if _, err := GetSQLEntry("hot1"); err != nil {
		t.Errorf("hot1 should be registered: %v", err)
	}

	if err := SetHotUpdate(""); err != nil {
		t.Fatalf("SetHotUpdate(stop): %v", err)
	}

	//停止后允许再次以新周期启动
	if err := SetHotUpdate("2h"); err != nil {
		t.Fatalf("SetHotUpdate(restart): %v", err)
	}

	if err := SetHotUpdate(""); err != nil {
		t.Fatalf("SetHotUpdate(stop again): %v", err)
	}
}

func TestStartTimerValidation(t *testing.T) {
	t.Cleanup(func() { SetHotUpdate("") })

	if err := startTimer("", "1s"); err == nil {
		t.Error("expected error for empty scan dir")
	}

	if err := startTimer("some/dir", "not-a-duration"); err == nil {
		t.Error("expected error for invalid duration")
	}
}

// func TestSqlPreProcess(t *testing.T) {
// 	cases := []struct {
// 		name string
// 		in   string
// 		flag int
// 		want string
// 	}{
// 		{"single brace", "where id = ${.id}", 1, "where id = '{.id}'"},
// 		{"double brace", "where id = ${{ .id }}", 2, "where id = '{{ .id }}'"},
// 		{"no match single", "where id = {.id}", 1, "where id = {.id}"},
// 		{"other flag", "where id = ${.id}", 9, "where id = ${.id}"},
// 	}

// 	for _, c := range cases {
// 		t.Run(c.name, func(t *testing.T) {
// 			if got := sqlPreProcess(c.in, c.flag); got != c.want {
// 				t.Errorf("sqlPreProcess(%q, %d) = %q, want %q", c.in, c.flag, got, c.want)
// 			}
// 		})
// 	}
// }

func TestIsNamedSQL(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"select * from t where id = :id", true},
		{"select * from t where id = 1", false},
		{"select a::text from t", false},
		{"select {a} from t", false},
	}

	for _, c := range cases {
		if got := isNamedSQL(c.in); got != c.want {
			t.Errorf("isNamedSQL(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestTplSqlType(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"select 1", 0},
		{"select * from t where id = {id}", 0},
		{"select * from t where id = {.id}", 1},
		{"select * from t where id = ${.id}", 1},
		{"select * from t where name = { upper(.name) }", 1},
		{"select * from t where id = {{ .id }}", 2},
		{"select * from t where id = ${{ .id }}", 2},
	}

	for _, c := range cases {
		if got := tplSqlType(c.in); got != c.want {
			t.Errorf("tplSqlType(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestGetSimpleSQL(t *testing.T) {
	jsx, err := toJsnx(map[string]any{"id": 7, "name": "O'Brien"})
	if err != nil {
		t.Fatalf("toJsnx: %v", err)
	}

	cases := []struct {
		name string
		tpl  string
		want string
	}{
		{"no placeholder", "select 1", "select 1"},
		{"plain placeholder", "where id = {id}", "where id = 7"},
		{"spaces inside braces", "where id = { id }", "where id = 7"},
		{"dollar adds quotes", "where name = ${name}", "where name = 'O''Brien'"},
		{"hash keeps raw", "where id = #{id}", "where id = 7"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := getSimpleSQL(c.tpl, jsx)
			if err != nil {
				t.Fatalf("getSimpleSQL: %v", err)
			}

			if got != c.want {
				t.Errorf("getSimpleSQL(%q) = %q, want %q", c.tpl, got, c.want)
			}
		})
	}

	if _, err = getSimpleSQL("where id = {missing}", jsx); err == nil {
		t.Error("expected error for missing key")
	}
}

func TestGetSQL(t *testing.T) {
	cases := []struct {
		name   string
		tpl    string
		data   any
		dbType string
		want   string
	}{
		{"simple", "select * from t where id = {id}", map[string]any{"id": 7}, "mysql", "select * from t where id = 7"},
		{"single brace template", "select * from t where id = {.id}", map[string]any{"id": 7}, "mysql", "select * from t where id = 7"},
		{"single brace quoted", "select * from t where name = ${.name}", map[string]any{"name": "O'Brien"}, "mysql", "select * from t where name = 'O''Brien'"},
		{"double brace template", "select * from t where id = {{ .id }}", map[string]any{"id": 7}, "mysql", "select * from t where id = 7"},
		{"double brace quoted", "select * from t where name = ${{ .name }}", map[string]any{"name": "O'Brien"}, "mysql", "select * from t where name = 'O''Brien'"},
		{"builtin function", "select {{ now() }} from t", nil, "oracle", "select sysdate from t"},
		{"conditional", "select * from t where 1=1{{ if .flag }} and id = {{ .id }}{{ end }}", map[string]any{"flag": true, "id": 7}, "mysql", "select * from t where 1=1 and id = 7"},
		{"conditional false", "select * from t where 1=1{{ if .flag }} and id = {{ .id }}{{ end }}", map[string]any{"flag": false, "id": 7}, "mysql", "select * from t where 1=1"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := map[string]any{"dbName": "db1", "dbType": c.dbType}
			got, err := GetSQL(c.tpl, "", c.data, env)
			if err != nil {
				t.Fatalf("GetSQL(%q): %v", c.tpl, err)
			}

			if got != c.want {
				t.Errorf("GetSQL(%q) = %q, want %q", c.tpl, got, c.want)
			}
		})
	}
}

func TestGetSQLParseError(t *testing.T) {
	if _, err := GetSQL("{{ if }}", "", nil, nil); err == nil {
		t.Error("expected parse error")
	}
}

// TestGetSQLFunctionFragmentsAreNotEscaped 内置函数返回的SQL片段不能被二次转义,
// 但普通数据值仍需转义单引号
func TestGetSQLFunctionFragmentsAreNotEscaped(t *testing.T) {
	cases := []struct {
		name   string
		tpl    string
		data   any
		dbType string
		want   string
	}{
		{
			"sqlite now",
			"select {{ now() }} from t",
			nil,
			"sqlite",
			"select datetime('now') from t",
		},
		{
			"in clause",
			"select * from t where id{{ in(.ids) }}",
			map[string]any{"ids": []any{"a", "b"}},
			"mysql",
			"select * from t where id in ('a','b')",
		},
		{
			"alias",
			"select {{ alias(.cols) }} from t",
			map[string]any{"cols": "a.b, c.d"},
			"mysql",
			`select a.b "b", c.d "d" from t`,
		},
		{
			"data value still escaped",
			"select '{{ .name }}' from t",
			map[string]any{"name": "O'Brien"},
			"mysql",
			"select 'O''Brien' from t",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := map[string]any{"dbName": "db1", "dbType": c.dbType}
			got, err := GetSQL(c.tpl, "", c.data, env)
			if err != nil {
				t.Fatalf("GetSQL(%q): %v", c.tpl, err)
			}

			if got != c.want {
				t.Errorf("GetSQL(%q) = %q, want %q", c.tpl, got, c.want)
			}
		})
	}
}

// TestGetSQLDbTypeFallback env 缺少 dbType 时, 用数据库配置兜底
func TestGetSQLDbTypeFallback(t *testing.T) {
	t.Cleanup(ClearAllDb)

	dbName := setupTestDB(t, "db_fallback")

	got, err := GetSQL("select {{ now() }} from t", dbName, nil, map[string]any{"custom": 1})
	if err != nil {
		t.Fatalf("GetSQL: %v", err)
	}

	if want := "select datetime('now') from t"; got != want {
		t.Errorf("GetSQL = %q, want %q", got, want)
	}
}
