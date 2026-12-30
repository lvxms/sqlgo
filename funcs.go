package sqlgo

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/lvxms/ctpl"
)

var (
	fnMap = make(map[string]any)
)

// sqlFragment 表示模板函数生成的SQL片段。
// ctpl 的 SetEscapeQuote 会把所有被替换的 string 中的单引号加倍,
// 而内置函数返回的是已经合法的SQL片段(其中本就包含引号), 不能被二次转义。
// 因此注册到模板的函数统一返回该非 string 类型, 由 String() 输出原始片段;
// 普通数据值({{ .field }})仍然走 ctpl 的转义逻辑。
type sqlFragment struct {
	text string
}

func (f sqlFragment) String() string { return f.text }

func sqlRaw(s string) sqlFragment { return sqlFragment{text: s} }

func init() {
	fnMap["now"] = func(env ctpl.Env) sqlFragment { return sqlRaw(now(env)) }
	fnMap["date"] = func(env ctpl.Env, gapDay int, trunc ...bool) sqlFragment {
		return sqlRaw(date(env, gapDay, trunc...))
	}
	fnMap["dtAdd"] = func(env ctpl.Env, dtStr string, interval int) sqlFragment {
		return sqlRaw(dtAdd(env, dtStr, interval))
	}
	fnMap["dtToStr"] = func(env ctpl.Env, exprStr string) sqlFragment {
		return sqlRaw(dtToStr(env, exprStr))
	}
	fnMap["dToStr"] = func(env ctpl.Env, exprStr string) sqlFragment {
		return sqlRaw(dToStr(env, exprStr))
	}
	fnMap["strToDt"] = func(env ctpl.Env, exprStr string) sqlFragment {
		return sqlRaw(strToDt(env, exprStr))
	}
	fnMap["strToD"] = func(env ctpl.Env, exprStr string) sqlFragment {
		return sqlRaw(strToD(env, exprStr))
	}
	fnMap["in"] = func(env ctpl.Env, args []any, argType ...int) sqlFragment {
		return sqlRaw(in(env, args, argType...))
	}
	fnMap["alias"] = func(env ctpl.Env, exprStr string) sqlFragment {
		return sqlRaw(alias(env, exprStr))
	}
	fnMap["select"] = func(env ctpl.Env, exprStr string) sqlFragment {
		return sqlRaw(sqlSelect(env, exprStr))
	}

	fnMap["set"] = func(env ctpl.Env, dataMap map[string]any, cols string, exColArr ...string) sqlFragment {
		return sqlRaw(updateSet(env, dataMap, cols, exColArr...))
	}

	fnMap["kvstr"] = func(env ctpl.Env, dataMap map[string]any, cols string, exColArr ...string) sqlFragment {
		return sqlRaw(keyval(env, dataMap, cols, exColArr...))
	}
}

// dbTypeOf 安全读取模板环境中的数据库类型, 缺失或非字符串时返回空字符串,
// 避免模板执行时因类型断言失败而 panic
func dbTypeOf(env ctpl.Env) string {
	if val, ok := env["dbType"]; ok {
		if dbType, ok := val.(string); ok {
			return strings.ToLower(strings.TrimSpace(dbType))
		}
	}

	return ""
}

func upsetSplitToMap(cols string) map[string]int {
	colMap := make(map[string]int)

	if strings.TrimSpace(cols) == "" {
		return colMap
	}

	colArr := strings.Split(cols, ",")
	for _, colStr := range colArr {
		colStr := strings.TrimSpace(colStr)
		if colStr == "" {
			continue
		}

		prefix := colStr[0:1]
		if prefix == "$" {
			colName := strings.TrimSpace(colStr[1:])
			colMap[colName] = 0

		} else if prefix == "#" {
			colName := strings.TrimSpace(colStr[1:])
			colMap[colName] = 1

		} else if prefix == "@" {
			if colStr[0:2] == "@@" {
				colName := strings.TrimSpace(colStr[2:])
				colMap[colName] = 3
			} else {
				colName := strings.TrimSpace(colStr[1:])
				colMap[colName] = 2
			}
		} else {
			colMap[colStr] = 0
		}
	}

	return colMap
}

// 动态生成 Update Set 子语句
// cols: 包含的列以逗号分隔, 前缀$字符串, #数字, @日期 2006-01-02(yyyy-mm-dd),  @@日期时间 2006-01-02 15:04:05
// exColArr 要排斥的列以逗号分隔,
func updateSet(env ctpl.Env, dataMap map[string]any, cols string, exColArr ...string) string {
	kvStr := keyval(env, dataMap, cols, exColArr...)
	return "Set " + kvStr
}

func keyval(env ctpl.Env, dataMap map[string]any, cols string, exColArr ...string) string {
	exCols := ""
	if len(exColArr) > 0 {
		exCols = exColArr[0]
	}

	colMap := upsetSplitToMap(cols)
	exColMap := upsetSplitToMap(exCols)

	buf := &bytes.Buffer{}
	num := 0

	for key, val := range dataMap {
		flag, ok := colMap[key]
		if !ok {
			//不存在，不需要列改
			continue
		}

		_, exOk := exColMap[key]
		if exOk {
			//排斥
			continue
		}

		if num > 0 {
			buf.WriteString(", ")
		}

		if flag == 1 {
			//数字
			buf.WriteString(fmt.Sprintf("%s = %v", key, val))
		} else if flag == 2 {
			//日期
			buf.WriteString(fmt.Sprintf("%s = %s", key, strToD(env, fmt.Sprintf("'%s'", val.(string)))))
		} else if flag == 3 {
			//日期时间
			buf.WriteString(fmt.Sprintf("%s = %v", key, strToDt(env, fmt.Sprintf("'%s'", val.(string)))))
		} else {
			//0及其他：字符串
			buf.WriteString(fmt.Sprintf("%s = '%v'", key, val))
		}
		num++
	}

	return buf.String()
}

func now(env ctpl.Env) string {
	dbType := dbTypeOf(env)
	switch dbType {
	case "oracle", "dm":
		return "sysdate"
	case "mssql", "sqlserver", "sybase":
		return "getdate()"
	case "postgres", "mysql", "kingbase":
		return "now()"
	case "sqlite":
		return "datetime('now', 'localtime')"
	default:
		return fmt.Sprintf(`'func now not supported on %s db'`, dbType)
	}
}
func date(env ctpl.Env, gapDay int, trunc ...bool) string {
	retStr := ""
	truncFlag := false
	if len(trunc) > 0 {
		truncFlag = trunc[0]
	}

	dbType := dbTypeOf(env)
	switch dbType {
	case "oracle", "dm":
		if gapDay == 0 {
			retStr = "sysdate"
		} else {
			retStr = fmt.Sprintf(`(sysdate + %d)`, gapDay)
		}

		if truncFlag {
			retStr = fmt.Sprintf(`trunc(%s)`, retStr)
		}
		return retStr

	case "mssql", "sqlserver", "sybase":
		if gapDay == 0 {
			retStr = "getdate()"
		} else {
			retStr = fmt.Sprintf(`dateAdd(dd, %d, getdate())`, gapDay)
		}

		if truncFlag {
			retStr = fmt.Sprintf(`cast(convert(varchar(10), %s, 120) as datetime)`, retStr)
		}

		return retStr

	case "postgres", "kingbase":
		if gapDay == 0 {
			retStr = "now()"
		} else {
			retStr = fmt.Sprintf(`(now() + interval '%d day')`, gapDay)
		}

		if truncFlag {
			retStr = fmt.Sprintf(`cast(cast(%s as date) as timestamp)`, retStr)
		}

		return retStr

	case "mysql":
		if gapDay == 0 {
			retStr = "now()"
		} else {
			retStr = fmt.Sprintf(`(now() + interval %d day)`, gapDay)
		}

		if truncFlag {
			retStr = fmt.Sprintf(`cast(date(%s) as datetime)`, retStr)
		}

		return retStr

	case "sqlite":
		if gapDay == 0 {
			retStr = "datetime('now', 'localtime')"
		} else {
			retStr = fmt.Sprintf(`datetime('now', '%d day')`, gapDay)
		}

		if truncFlag {
			retStr = fmt.Sprintf(`datetime(date(%s))`, retStr)
		}

		return retStr

	default:
		return fmt.Sprintf(`'func date not supported on %s db'`, dbType)
	}
}
func dtAdd(env ctpl.Env, dtStr string, interval int) string {
	dbType := dbTypeOf(env)
	switch dbType {
	case "oracle", "dm":
		return fmt.Sprintf(`(%s + %d)`, dtStr, interval)
	case "mssql", "sqlserver", "sybase":
		return fmt.Sprintf(`DateAdd(dd, %d, %s)`, interval, dtStr)
	case "postgres":
		return fmt.Sprintf(`(%s + INTERVAL '%d days')`, dtStr, interval)
	case "mysql":
		//date_add(now(), interval 2 day)
		return fmt.Sprintf(`(%s + interval %d day)`, dtStr, interval)
	case "kingbase":
		return fmt.Sprintf(`(%s + interval '%d days')`, dtStr, interval)
	case "sqlite":
		return fmt.Sprintf(`datetime(%s, '%d days')`, dtStr, interval)

	default:
		return fmt.Sprintf(`'func dateAdd not supported on %s db'`, dbType)
	}
}
func dtToStr(env ctpl.Env, exprStr string) string {
	dbType := dbTypeOf(env)
	switch dbType {
	case "oracle", "dm":
		return fmt.Sprintf(`to_char(%s, 'yyyy-mm-dd hh24:mi:ss')`, exprStr)

	case "mssql", "sqlserver", "sybase":
		return fmt.Sprintf(`convert(varchar(20), %s, 120)`, exprStr)

	case "postgres":
		return fmt.Sprintf(`to_char(%s, 'yyyy-mm-dd hh24:mi:ss')`, exprStr)

	case "mysql":
		return fmt.Sprintf(`date_format(%s, '%%Y-%%m-%%d %%H:%%i:%%s')`, exprStr) //%% 第一个为转义符，第二个为%
	case "kingbase":
		return fmt.Sprintf(`to_char(%s, 'yyyy-mm-dd hh24:mi:ss')`, exprStr)
	case "sqlite":
		return fmt.Sprintf(`strftime('%%Y-%%m-%%d %%H:%%M:%%S', %s)`, exprStr)
	default:
		return fmt.Sprintf(`'func dtToStr not supported on %s db'`, dbType)
	}
}
func dToStr(env ctpl.Env, exprStr string) string {
	dbType := dbTypeOf(env)
	switch dbType {
	case "oracle", "dm":
		return fmt.Sprintf(`to_char(%s, 'yyyy-mm-dd')`, exprStr)

	case "mssql", "sqlserver", "sybase":
		return fmt.Sprintf(`convert(varchar(10), %s, 120)`, exprStr)

	case "postgres":
		return fmt.Sprintf(`to_char(%s, 'yyyy-mm-dd')`, exprStr)

	case "mysql":
		return fmt.Sprintf(`date_format(%s, '%%Y-%%m-%%d')`, exprStr) //%% 第一个为转义符，第二个为%
	case "kingbase":
		return fmt.Sprintf(`to_char(%s, 'yyyy-mm-dd')`, exprStr)
	case "sqlite":
		return fmt.Sprintf(`strftime('%%Y-%%m-%%d', %s)`, exprStr)
	default:
		return fmt.Sprintf(`'func dToStr not supported on %s db'`, dbType)
	}
}
func strToDt(env ctpl.Env, exprStr string) string {
	dbType := dbTypeOf(env)
	switch dbType {
	case "oracle", "dm":
		return fmt.Sprintf(`to_timestamp(%s, 'yyyy-mm-dd hh24:mi:ss')`, exprStr)

	case "mssql", "sqlserver", "sybase":
		return fmt.Sprintf(`cast(%s as Datetime)`, exprStr)

	case "postgres":
		return fmt.Sprintf(`to_timestamp(%s, 'yyyy-mm-dd hh24:mi:ss')`, exprStr)

	case "mysql":
		return fmt.Sprintf(`str_to_date(%s, '%%Y-%%m-%%d %%H:%%i:%%s')`, exprStr) //%% 第一个为转义符，第二个为%
	case "kingbase":
		return fmt.Sprintf(`to_timestamp(%s, 'yyyy-mm-dd hh24:mi:ss')`, exprStr)
	case "sqlite":
		return fmt.Sprintf(`datetime(%s)`, exprStr)
	default:
		return fmt.Sprintf(`'func strToDt not supported on %s db'`, dbType)
	}
}
func strToD(env ctpl.Env, exprStr string) string {
	dbType := dbTypeOf(env)
	switch dbType {
	case "oracle", "dm":
		return fmt.Sprintf(`to_date(%s, 'yyyy-mm-dd')`, exprStr)

	case "mssql", "sqlserver", "sybase":
		return fmt.Sprintf(`cast(%s as Datetime)`, exprStr)

	case "postgres":
		return fmt.Sprintf(`to_date(%s, 'yyyy-mm-dd')`, exprStr)

	case "mysql":
		return fmt.Sprintf(`str_to_date(%s, '%%Y-%%m-%%d')`, exprStr) //%% 第一个为转义符，第二个为%
	case "kingbase":
		return fmt.Sprintf(`to_date(%s, 'yyyy-mm-dd')`, exprStr)
	case "sqlite":
		return fmt.Sprintf(`datetime(%s)`, exprStr)
	default:
		return fmt.Sprintf(`'func strToD not supported on %s db'`, dbType)
	}
}
func in(env ctpl.Env, args []any, argType ...int) string {
	//argType 0: 字符串, 1: 数字, 2: 日期时间, 3: 日期
	argFlag := 0
	if len(argType) > 0 {
		argFlag = argType[0]
	}

	//空列表不能生成 in (), 否则不是合法SQL
	if len(args) == 0 {
		return " in (null)"
	}

	buf := bytes.NewBufferString(" in (")
	for i, arg := range args {
		if i > 0 {
			buf.WriteString(",")
		}

		if argFlag == 0 {
			argStr := fmt.Sprintf("%v", arg)
			argStr = strings.ReplaceAll(argStr, "'", "''") //转义
			buf.WriteString(fmt.Sprintf(`'%v'`, argStr))

		} else if argFlag == 1 {
			buf.WriteString(fmt.Sprintf(`%v`, arg))

		} else if argFlag == 2 {
			argStr := fmt.Sprintf("'%v'", arg) // 日期时间转换为字符串
			argStr = strToDt(env, argStr)      // 转为使用函数字符串

			buf.WriteString(argStr)

		} else if argFlag == 3 {
			argStr := fmt.Sprintf("'%v'", arg) // 日期时间转换为字符串
			argStr = strToD(env, argStr)       // 转为使用函数字符串

			buf.WriteString(argStr)
		}
	}
	buf.WriteString(")")
	return buf.String()
}

// alias 解析select字段串，生成带引号别名的字符串
func alias(env ctpl.Env, exprStr string) string {
	items := splitSelectItems(exprStr)

	// 记录别名使用计数：key=别名基础名，value=已使用次数
	usedCount := make(map[string]int)
	type itemInfo struct {
		expr     string
		rawAlias string // 用户手写别名，为空代表没有
	}
	var list []itemInfo

	for _, s := range items {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}

		expr, rawAlias := splitExprAndAlias(s)
		// 剥离别名外层双引号
		rawAlias = trimAliasQuote(rawAlias)
		list = append(list, itemInfo{
			expr:     expr,
			rawAlias: rawAlias,
		})
		if rawAlias != "" {
			usedCount[rawAlias]++
		}
	}

	// 分配最终别名
	var out []string
	for _, info := range list {
		var finalAlias string
		if info.rawAlias != "" {
			// 用户指定别名，直接使用
			finalAlias = info.rawAlias
		} else {
			// 没有手写别名：判断是否是 table.col 简单字段
			baseName := extractSimpleColumn(info.expr)
			if baseName != "" {
				// 是 a.col 或 col 形式，使用 baseName + 自增后缀
				cnt := usedCount[baseName]
				if cnt == 0 {
					finalAlias = baseName
				} else {
					finalAlias = baseName + strconv.Itoa(cnt)
				}
				usedCount[baseName]++
			} else {
				// 函数表达式，走 c 序列
				seq := 1
				for {
					cand := "c" + strconv.Itoa(seq)
					if usedCount[cand] == 0 {
						finalAlias = cand
						usedCount[cand]++
						break
					}
					seq++
				}
			}
		}
		out = append(out, fmt.Sprintf(`%s "%s"`, info.expr, finalAlias))
	}
	return strings.Join(out, ", ")
}

// trimAliasQuote 剥离别名两端成对的双引号
func trimAliasQuote(s string) string {
	if strings.HasPrefix(s, `"`) && strings.HasSuffix(s, `"`) && len(s) >= 2 {
		return s[1 : len(s)-1]
	}
	return s
}

// splitSelectItems 分割select字段，忽略括号内部逗号
func splitSelectItems(s string) []string {
	var res []string
	var buf strings.Builder
	paren := 0
	for _, r := range s {
		switch r {
		case '(':
			paren++
			buf.WriteRune(r)
		case ')':
			paren--
			buf.WriteRune(r)
		case ',':
			if paren == 0 {
				res = append(res, buf.String())
				buf.Reset()
			} else {
				buf.WriteRune(r)
			}
		default:
			buf.WriteRune(r)
		}
	}
	if buf.Len() > 0 {
		res = append(res, buf.String())
	}
	return res
}

// splitExprAndAlias 拆分【表达式】和【后面的别名】
// 识别显式别名(expr AS alias) 与隐式别名(expr alias)。
// 最后一段若跟在运算符后面(如 "a.b + c.d"), 则它是表达式的一部分而不是别名。
func splitExprAndAlias(s string) (expr, alias string) {
	parts := tokenSplitBySpace(s)
	if len(parts) < 2 {
		return s, ""
	}

	last := parts[len(parts)-1]
	// 如果最后一段包含括号，说明不是别名，整个都是表达式
	if strings.ContainsAny(last, "()") {
		return s, ""
	}

	prev := strings.ToLower(parts[len(parts)-2])
	if prev == "as" {
		expr = strings.TrimSpace(strings.Join(parts[:len(parts)-2], " "))
		return expr, last
	}

	if isSqlOperator(prev) {
		return s, ""
	}

	expr = strings.TrimSpace(strings.Join(parts[:len(parts)-1], " "))
	alias = last
	return expr, alias
}

// isSqlOperator 判断token是否为运算符, 其后不允许出现隐式别名。
// 仅当整个token全部由运算符字符组成时才算, 避免 count(*) 之类被误判。
func isSqlOperator(s string) bool {
	if s == "" {
		return false
	}

	for _, r := range s {
		if !strings.ContainsRune("+-*/%<>=!|&,", r) {
			return false
		}
	}

	return true
}

// reSpace 匹配非空白token, 预编译避免每次调用都重新编译正则
var reSpace = regexp.MustCompile(`\S+`)

// tokenSplitBySpace 按空白分割，提取所有非空白token
func tokenSplitBySpace(s string) []string {
	return reSpace.FindAllString(s, -1)
}

// extractSimpleColumn 判断是否是简单字段：col 或者 tbl.col
// 返回后缀名；如果包含括号、运算符等，返回空字符串
var reSimpleCol = regexp.MustCompile(`^([a-zA-Z0-9_]+)\.([a-zA-Z0-9_]+)$|^([a-zA-Z0-9_]+)$`)

func extractSimpleColumn(expr string) string {
	expr = strings.TrimSpace(expr)
	m := reSimpleCol.FindStringSubmatch(expr)
	if m == nil {
		return ""
	}
	if m[2] != "" {
		// tbl.col，取后面
		return m[2]
	}
	return m[3]
}

func sqlSelect(env ctpl.Env, exprStr string) string {
	aliasStr := alias(env, exprStr)
	return fmt.Sprintf(`select %s`, aliasStr)
}
