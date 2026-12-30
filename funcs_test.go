package sqlgo

import (
	"testing"

	"github.com/lvxms/ctpl"
)

func TestDbTypeOf(t *testing.T) {
	cases := []struct {
		name string
		env  ctpl.Env
		want string
	}{
		{"normal", ctpl.Env{"dbType": "MySQL"}, "mysql"},
		{"with spaces", ctpl.Env{"dbType": " oracle "}, "oracle"},
		{"missing key", ctpl.Env{}, ""},
		{"nil map", nil, ""},
		{"wrong type", ctpl.Env{"dbType": 123}, ""},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := dbTypeOf(c.env); got != c.want {
				t.Errorf("dbTypeOf(%v) = %q, want %q", c.env, got, c.want)
			}
		})
	}
}

func TestNowByDbType(t *testing.T) {
	cases := []struct {
		dbType string
		want   string
	}{
		{"oracle", "sysdate"},
		{"dm", "sysdate"},
		{"mssql", "getdate()"},
		{"sqlserver", "getdate()"},
		{"sybase", "getdate()"},
		{"postgres", "now()"},
		{"mysql", "now()"},
		{"kingbase", "now()"},
		{"sqlite", "datetime('now')"},
		{"db2", "'func now not supported on db2 db'"},
	}

	for _, c := range cases {
		t.Run(c.dbType, func(t *testing.T) {
			if got := now(ctpl.Env{"dbType": c.dbType}); got != c.want {
				t.Errorf("now(%q) = %q, want %q", c.dbType, got, c.want)
			}
		})
	}
}

func TestDateByDbType(t *testing.T) {
	cases := []struct {
		dbType string
		gapDay int
		trunc  bool
		want   string
	}{
		{"oracle", 0, false, "sysdate"},
		{"oracle", 2, false, "(sysdate + 2)"},
		{"oracle", 2, true, "trunc((sysdate + 2))"},
		{"mssql", 1, false, "dateAdd(dd, 1, getdate())"},
		{"mysql", 0, false, "now()"},
		{"mysql", 3, false, "(now() + interval 3 day)"},
		{"mysql", 3, true, "cast(date((now() + interval 3 day)) as datetime)"},
		{"postgres", 5, false, "(now() + interval '5 day')"},
		{"sqlite", 1, false, "datetime('now', '1 day')"},
		{"db2", 1, false, "'func date not supported on db2 db'"},
	}

	for _, c := range cases {
		t.Run(c.dbType, func(t *testing.T) {
			got := date(ctpl.Env{"dbType": c.dbType}, c.gapDay, c.trunc)
			if got != c.want {
				t.Errorf("date(%q, %d, %v) = %q, want %q", c.dbType, c.gapDay, c.trunc, got, c.want)
			}
		})
	}
}

func TestDtAddByDbType(t *testing.T) {
	cases := []struct {
		dbType string
		want   string
	}{
		{"oracle", "(hiredate + 2)"},
		{"mssql", "DateAdd(dd, 2, hiredate)"},
		{"postgres", "(hiredate + INTERVAL '2 days')"},
		{"mysql", "(hiredate + interval 2 day)"},
		{"kingbase", "(hiredate + interval '2 days')"},
		{"sqlite", "datetime(hiredate, '2 days')"},
		{"db2", "'func dateAdd not supported on db2 db'"},
	}

	for _, c := range cases {
		t.Run(c.dbType, func(t *testing.T) {
			if got := dtAdd(ctpl.Env{"dbType": c.dbType}, "hiredate", 2); got != c.want {
				t.Errorf("dtAdd(%q) = %q, want %q", c.dbType, got, c.want)
			}
		})
	}
}

func TestDtToStrByDbType(t *testing.T) {
	cases := []struct {
		dbType string
		want   string
	}{
		{"oracle", "to_char(hiredate, 'yyyy-mm-dd hh24:mi:ss')"},
		{"dm", "to_char(hiredate, 'yyyy-mm-dd hh24:mi:ss')"},
		{"mssql", "convert(varchar(20), hiredate, 120)"},
		{"postgres", "to_char(hiredate, 'yyyy-mm-dd hh24:mi:ss')"},
		{"mysql", "date_format(hiredate, '%Y-%m-%d %H:%i:%s')"},
		{"sqlite", "strftime('%Y-%m-%d %H:%M:%S', hiredate)"},
	}

	for _, c := range cases {
		t.Run(c.dbType, func(t *testing.T) {
			if got := dtToStr(ctpl.Env{"dbType": c.dbType}, "hiredate"); got != c.want {
				t.Errorf("dtToStr(%q) = %q, want %q", c.dbType, got, c.want)
			}
		})
	}
}

func TestDToStrByDbType(t *testing.T) {
	cases := []struct {
		dbType string
		want   string
	}{
		{"oracle", "to_char(hiredate, 'yyyy-mm-dd')"},
		{"mssql", "convert(varchar(10), hiredate, 120)"},
		{"postgres", "to_char(hiredate, 'yyyy-mm-dd')"},
		{"mysql", "date_format(hiredate, '%Y-%m-%d')"},
		{"sqlite", "strftime('%Y-%m-%d', hiredate)"},
	}

	for _, c := range cases {
		t.Run(c.dbType, func(t *testing.T) {
			if got := dToStr(ctpl.Env{"dbType": c.dbType}, "hiredate"); got != c.want {
				t.Errorf("dToStr(%q) = %q, want %q", c.dbType, got, c.want)
			}
		})
	}
}

func TestStrToDtByDbType(t *testing.T) {
	cases := []struct {
		dbType string
		want   string
	}{
		{"oracle", "to_timestamp('t', 'yyyy-mm-dd hh24:mi:ss')"},
		{"mssql", "cast('t' as Datetime)"},
		{"postgres", "to_timestamp('t', 'yyyy-mm-dd hh24:mi:ss')"},
		{"mysql", "str_to_date('t', '%Y-%m-%d %H:%i:%s')"},
		{"sqlite", "datetime('t')"},
	}

	for _, c := range cases {
		t.Run(c.dbType, func(t *testing.T) {
			if got := strToDt(ctpl.Env{"dbType": c.dbType}, "'t'"); got != c.want {
				t.Errorf("strToDt(%q) = %q, want %q", c.dbType, got, c.want)
			}
		})
	}
}

func TestStrToDByDbType(t *testing.T) {
	cases := []struct {
		dbType string
		want   string
	}{
		{"oracle", "to_date('t', 'yyyy-mm-dd')"},
		{"mssql", "cast('t' as Datetime)"},
		{"postgres", "to_date('t', 'yyyy-mm-dd')"},
		{"mysql", "str_to_date('t', '%Y-%m-%d')"},
		{"sqlite", "datetime('t')"},
	}

	for _, c := range cases {
		t.Run(c.dbType, func(t *testing.T) {
			if got := strToD(ctpl.Env{"dbType": c.dbType}, "'t'"); got != c.want {
				t.Errorf("strToD(%q) = %q, want %q", c.dbType, got, c.want)
			}
		})
	}
}

func TestIn(t *testing.T) {
	cases := []struct {
		name    string
		args    []any
		argType []int
		want    string
	}{
		{"strings", []any{"a", "b"}, nil, " in ('a','b')"},
		{"numbers", []any{1, 2}, []int{1}, " in (1,2)"},
		{"escape quote", []any{"O'Brien"}, nil, " in ('O''Brien')"},
		{"empty", nil, nil, " in (null)"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := in(ctpl.Env{"dbType": "mysql"}, c.args, c.argType...)
			if got != c.want {
				t.Errorf("in() = %q, want %q", got, c.want)
			}
		})
	}
}

func TestInDateTime(t *testing.T) {
	got := in(ctpl.Env{"dbType": "mysql"}, []any{"2024-01-02 03:04:05"}, 2)
	if want := " in (str_to_date('2024-01-02 03:04:05', '%Y-%m-%d %H:%i:%s'))"; got != want {
		t.Errorf("in(datetime) = %q, want %q", got, want)
	}

	got = in(ctpl.Env{"dbType": "mysql"}, []any{"2024-01-02"}, 3)
	if want := " in (str_to_date('2024-01-02', '%Y-%m-%d'))"; got != want {
		t.Errorf("in(date) = %q, want %q", got, want)
	}
}

func TestAlias(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"single column", "a.b", `a.b "b"`},
		{"plain column", "deptName", `deptName "deptName"`},
		{"implicit alias", "a.b alias1", `a.b "alias1"`},
		{"explicit alias", "a.b AS alias1", `a.b "alias1"`},
		{"explicit alias lower case", "a.b as alias1", `a.b "alias1"`},
		{"function call keeps expression", "count(*) cnt", `count(*) "cnt"`},
		{"arithmetic is not an alias", "a.b + c.d", `a.b + c.d "c1"`},
		{"multiple columns", "a.b, c.d", `a.b "b", c.d "d"`},
		{"duplicated base name", "a.b, c.b", `a.b "b", c.b "b1"`},
		{"empty items are skipped", "a.b,,c.d", `a.b "b", c.d "d"`},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := alias(ctpl.Env{"dbType": "mysql"}, c.in); got != c.want {
				t.Errorf("alias(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestSqlSelect(t *testing.T) {
	got := sqlSelect(ctpl.Env{"dbType": "mysql"}, "a.b, c.d")
	if want := `select a.b "b", c.d "d"`; got != want {
		t.Errorf("select(...) = %q, want %q", got, want)
	}
}

func TestSplitExprAndAlias(t *testing.T) {
	cases := []struct {
		in       string
		wantExpr string
		wantAs   string
	}{
		{"a.b", "a.b", ""},
		{"a.b alias1", "a.b", "alias1"},
		{"a.b AS alias1", "a.b", "alias1"},
		{"count(*) cnt", "count(*)", "cnt"},
		{"a.b + c.d", "a.b + c.d", ""},
		{"sum(a)", "sum(a)", ""},
	}

	for _, c := range cases {
		expr, as := splitExprAndAlias(c.in)
		if expr != c.wantExpr || as != c.wantAs {
			t.Errorf("splitExprAndAlias(%q) = (%q, %q), want (%q, %q)", c.in, expr, as, c.wantExpr, c.wantAs)
		}
	}
}

func TestIsSqlOperator(t *testing.T) {
	ops := []string{"+", "-", "*", "/", "%", "<=", ">=", "!=", "||", "&", ","}
	for _, op := range ops {
		if !isSqlOperator(op) {
			t.Errorf("isSqlOperator(%q) = false, want true", op)
		}
	}

	notOps := []string{"", "count(*)", "a+b", "AS", "alias1"}
	for _, s := range notOps {
		if isSqlOperator(s) {
			t.Errorf("isSqlOperator(%q) = true, want false", s)
		}
	}
}

func TestTokenSplitBySpace(t *testing.T) {
	got := tokenSplitBySpace("  a.b   +  c.d  ")
	if len(got) != 3 || got[0] != "a.b" || got[1] != "+" || got[2] != "c.d" {
		t.Errorf("tokenSplitBySpace = %v", got)
	}
}

func TestFnMapRegistered(t *testing.T) {
	want := []string{"now", "date", "dtAdd", "dtToStr", "dToStr", "strToDt", "strToD", "in", "alias", "select"}
	for _, k := range want {
		if _, ok := fnMap[k]; !ok {
			t.Errorf("fnMap missing %q", k)
		}
	}
}
