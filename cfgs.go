package sqlgo

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lvxms/ctpl"
	"github.com/lvxms/jsnx"
)

var (
	fileMap = make(map[string]*fileEntry)
	sqlMap  = make(map[string]*sqlEntry)
	fMu     sync.RWMutex
	sMu     sync.RWMutex

	dotRegex     = regexp.MustCompile(`\{(.*?\s)?\.[^\d].*?\}|\{(.*?\s)?\.\}`)    //dotRegex.MatchString(s)	`{.abc}`  判断是否为单大括号
	singleReg    = regexp.MustCompile(`\{[^}{(]*[a-zA-Z0-9_] *\([^)]*\)[^}{]*\}`) // {a(1)}   //无点,判断是否有函数调用
	simpleSqlReg = regexp.MustCompile(`[$|#]?{([A-Za-z0-9-_ ]*)}`)                //"[$|#]{([A-Za-z0-9-_ ]*)}"

	//判断tplStr 是否包含命名参数(:name); 排除 :: (PostgreSQL 类型转换等场景)
	colonReg = regexp.MustCompile(`[^a-zA-Z0-9{:]:`)

	dPreReg = regexp.MustCompile(`\$\{\{([^{}]+)\}\}`) //双大括号模板预处理	s = dPreReg.ReplaceAllString(s, "'{{$1}}'")
	sPreReg = regexp.MustCompile(`\$\{([^{}]+)\}`)     //单大括号模板预处理	s = sPreReg.ReplaceAllString(s, "'{$1}'")

	sqlXmlBakReg = regexp.MustCompile(`.*(old|bak).*\.xml$`) //是否为备份文件

	////Sql热更新
	timerId *time.Timer
	scaning bool = false
	scanDir string
	scanMu  sync.Mutex //保护 timerId / scaning / scanDir 的并发访问
)

type fileEntry struct {
	FileName string    // 文件名
	ModTime  time.Time // 最后修改时间
	JsPath   string    // 文件路径
	Props    map[string]any
}
type sqlEntry struct {
	SqlId    string
	DbName   string
	FileName string
	SubIds   string
	Alias    string
	Ext      string
	Desc     string
	TplStr   string

	JsFns map[string]string
}

// ==========================================================
type CfgProp struct {
	Name  string `xml:"name,attr"`
	Value string `xml:"value,attr"`
	Text  string `xml:",innerxml"`
}

type CfgProps struct {
	PropArry []CfgProp `xml:"prop"`
}

type CfgJsFn struct {
	FnName string `xml:"name,attr"`
	FnBody string `xml:",innerxml"`
}

type CfgJsFns struct {
	JsFnArry []CfgJsFn `xml:"jsfn"`
}

type CfgSqlTpl struct {
	TplStr string `xml:",innerxml"`
}

type CfgSql struct {
	Id      string    `xml:"id,attr"`      //SQL语句Id, 所有的Id值不能重复
	DbName  string    `xml:"dbname,attr"`  //数据库名称, 和./config/config.xml 中<db dbname> 保持一致
	Ext     string    `xml:"ext,attr"`     //扩展信息
	Value   string    `xml:"value,attr"`   //Value值,无值时取 Text
	Text    string    `xml:",innerxml"`    //复杂数据保存在此处
	Alias   string    `xml:"alias,attr"`   //结果集别名(默认为Id)
	ChildId string    `xml:"childid,attr"` //关联子ID
	SubIds  string    `xml:"subids,attr"`
	Desc    string    `xml:"desc,attr"`
	JsFns   CfgJsFns  `xml:"jsfns"`
	Tpl     CfgSqlTpl `xml:"tpl"`
}

type CfgSqls struct {
	Props   CfgProps `xml:"props"`
	SqlArry []CfgSql `xml:"sql"`
	JsPath  string   `xml:"jspath,attr"`
}

// 获取模板字符串
func (s CfgSql) GetTplStr() string {
	tplStr := strings.TrimSpace(s.Tpl.TplStr)
	if tplStr != "" {
		return tplStr
	}

	jsFnNums := len(s.JsFns.JsFnArry)
	if jsFnNums > 0 {
		return strings.TrimSpace(s.Value)
	} else {
		sqlText := strings.TrimSpace(s.Text)
		if sqlText == "" {
			return strings.TrimSpace(s.Value)
		} else {
			return sqlText
		}
	}
}

// 获取子查询列表，以逗号分隔
func (s CfgSql) GetSubIds() string {
	subIds := strings.TrimSpace(s.SubIds)
	childid := strings.TrimSpace(s.ChildId)

	if subIds != "" {
		return subIds
	}

	return childid
}

// 获取属性值(作为环境变量值)
func (s CfgProp) GetPropValue() string {
	envStr := strings.TrimSpace(s.Text)
	if envStr != "" {
		return envStr
	}

	return strings.TrimSpace(s.Value)
}

// 获取JsFnMap
func (fns CfgJsFns) ToMap() map[string]string {
	jsFnMap := make(map[string]string)
	for _, jsFn := range fns.JsFnArry {
		jsFnMap[strings.TrimSpace(jsFn.FnName)] = strings.TrimSpace(jsFn.FnBody)
	}

	return jsFnMap
}

//=============================================================
/**
 * 获取SQL字符串
 * @param inArgs 输入参数
 * @return SQL字符串
 */
func (sEn *sqlEntry) GenSQL(inArgs any, dbEn *dbEntry) (string, error) {
	var props map[string]any

	fName := sEn.FileName
	if fName != "" {
		fEn, err := GetXmlFileEntry(fName)
		if err != nil {
			return "", err
		}

		props = fEn.Props
	}

	return GetSQL(sEn.TplStr, sEn.DbName, inArgs, mergeMap(GetEnv(dbEn), props))
}

func GetSQL(tplStr, dbName string, inArgs any, env map[string]any) (string, error) {
	jsx, err := toJsnx(inArgs)
	if err != nil {
		return "", fmt.Errorf("convert args to Jsnx err: %v", err)
	}

	//env 中缺少 dbType 时, 用数据库配置的环境变量兜底
	if _, ok := env["dbType"]; !ok && strings.TrimSpace(dbName) != "" {
		if dbEn, err2 := getDbEntry(dbName); err2 == nil && dbEn != nil {
			env = mergeMap(GetEnv(dbEn), env)
		}
	}

	tplType := tplSqlType(tplStr)
	if tplType == 0 {
		//简单模板
		return getSimpleSQL(tplStr, jsx)
	}

	return getComplexSQL(tplStr, tplType, jsx, env)
}

/**
 * 获取SQL模板类型
 */
func tplSqlType(tplStr string) int {
	if strings.Contains(tplStr, "{{") && strings.Contains(tplStr, "}}") {
		//双大括号模板
		return 2
	} else if dotRegex.MatchString(tplStr) {
		//单大括号模板
		return 1
	} else if singleReg.MatchString(tplStr) {
		//单大括号模板 中有函数调用
		return 1
	}

	//简单模板
	return 0
}

// toJsnx 统一入参为 jsnx.JsonHolder
// 支持: nil、JSON字符串、*jsnx.JsonHolder、[]any、map[string]any、[]map[string]any
// 注意: jsnx.JsonHolder 内部持有 sync.RWMutex, 按值传递会复制锁, 因此只接受指针形式
func toJsnx(data interface{}) (*jsnx.JsonHolder, error) {
	var (
		jsx    *jsnx.JsonHolder
		ok     bool
		jsxStr string
		err    error
	)

	if data == nil {
		//return nil, fmt.Errorf("data is nil")
		return &jsnx.JsonHolder{}, nil
	}

	jsx, ok = data.(*jsnx.JsonHolder)
	if ok {
		return jsx, nil
	}

	jsxStr, ok = data.(string)
	if ok {
		jsx = &jsnx.JsonHolder{}
		err = jsx.Parse(jsxStr)
		if err != nil {
			return nil, err
		}

		return jsx, nil
	}

	_, ok1 := data.(jsnx.ArryNode)
	_, ok2 := data.(jsnx.MapNode)
	_, ok3 := data.(jsnx.ArryMapNode)
	if ok1 || ok2 || ok3 {
		return &jsnx.JsonHolder{Data: data}, nil
	}

	return nil, fmt.Errorf("data not support")
}

func toString(obj interface{}) (string, error) {
	if obj == nil {
		return "", fmt.Errorf("obj is nil")
	}

	if bs, ok := obj.([]byte); ok {
		return string(bs), nil
	}

	if str, ok := obj.(string); ok {
		return str, nil
	}

	if intNum, ok := obj.(int); ok {
		return strconv.Itoa(intNum), nil
	}

	if intNum, ok := obj.(int32); ok {
		return strconv.FormatInt(int64(intNum), 10), nil
	}

	if intNum, ok := obj.(int64); ok {
		return strconv.FormatInt(intNum, 10), nil
	}

	if fltNum, ok := obj.(float32); ok {
		return fmt.Sprint(fltNum), nil
	}

	if fltNum, ok := obj.(float64); ok {
		return fmt.Sprint(fltNum), nil
	}

	if dtTime, ok := obj.(time.Time); ok {
		return dtTime.Format("2006-01-02 15:04:05"), nil
	}

	return "", fmt.Errorf("complex data")
}

func getSimpleSQL(tplStr string, jsx *jsnx.JsonHolder) (string, error) {
	sqlStr := strings.TrimSpace(tplStr)
	nameArry := simpleSqlReg.FindAllString(sqlStr, -1)
	for _, oName := range nameArry {
		//获取变量名称
		nName := strings.TrimSpace(simpleSqlReg.ReplaceAllString(oName, "$1"))

		jsxVal, err := jsx.Get(nName)
		if err != nil {
			return "", err
		}

		if jsxVal == nil {
			return "", fmt.Errorf("json(path=%v) not exist", nName)
		}

		nValue, err := toString(jsxVal)
		if err != nil {
			return "", fmt.Errorf("json(path=%v) complex data", nName)
		}

		nValue = strings.Trim(nValue, "'")             //去掉值两边的 单引号(')
		nValue = strings.ReplaceAll(nValue, "'", "''") //如果值的中间有单引号 则每个单引号 替换为 两个单引号

		if oName[:1] == "$" {
			sqlStr = strings.ReplaceAll(sqlStr, oName, "'"+nValue+"'")

		} else {
			sqlStr = strings.ReplaceAll(sqlStr, oName, nValue)
		}
	}

	return sqlStr, nil
}

func getComplexSQL(tplStr string, tplType int, jsx *jsnx.JsonHolder, env map[string]any) (string, error) {
	buf := bytes.Buffer{}

	preTplStr := sqlPreProcess(tplStr, tplType)

	tpl := ctpl.New("")
	if tplType == 1 {
		tpl.Delims("{", "}")
	} else if tplType == 2 {
		tpl.Delims("{{", "}}")
	}

	tpl.SetEscapeQuote(true)          // 设置转义引号
	tpl.SetCaseInsensitiveFuncs(true) // 设置函数名称不区分大小写
	tpl.SetEnv(env)                   // 设置环境变量
	tpl.Funcs(fnMap)                  // 设置函数

	_, err := tpl.Parse(preTplStr)
	if err != nil {
		return "", fmt.Errorf("parse tplSQL error: %v", err)
	}

	err = tpl.Execute(&buf, jsx.Data)
	if err != nil {
		return "", fmt.Errorf("execute tplSQL error: %v", err)
	}

	return buf.String(), nil
}

func sqlPreProcess(tplStr string, flag int) string {
	// if flag == 0 || flag == 1 {
	// 	return sPreReg.ReplaceAllString(tplStr, "'{$1}'")
	// } else if flag == 2 {
	// 	return dPreReg.ReplaceAllString(tplStr, "'{{$1}}'")
	// } else {
	// 	return tplStr
	// }

	//不再预处理，由ctpl模板引擎处理

	return tplStr
}

func AddXmlFileInfo(fileName, jsPath string, modTime time.Time, props map[string]any) error {
	fMu.Lock()
	defer fMu.Unlock()

	_, ok := fileMap[fileName]
	if ok {
		return fmt.Errorf("file %s already exists", fileName)
	}

	fileMap[fileName] = &fileEntry{
		FileName: fileName,
		ModTime:  modTime,
		JsPath:   jsPath,
		Props:    props,
	}
	return nil
}

func SetXmlFileInfo(fileName, jsPath string, modTime time.Time, props map[string]any) {
	fMu.Lock()
	defer fMu.Unlock()

	fEn, ok := fileMap[fileName]
	if !ok {
		//不存在
		fileMap[fileName] = &fileEntry{FileName: fileName, JsPath: jsPath, ModTime: modTime, Props: props}
	} else {
		fEn.FileName = fileName
		fEn.ModTime = modTime
		fEn.JsPath = jsPath
		fEn.Props = props

		fileMap[fileName] = fEn
	}
}

func GetXmlFileEntry(fileName string) (*fileEntry, error) {
	fMu.RLock()
	defer fMu.RUnlock()

	fEn, ok := fileMap[fileName]
	if !ok {
		return nil, fmt.Errorf("file %s not found", fileName)
	}
	return fEn, nil
}

// 设置SQL语句
func SetSQL(sqlId, dbName, fileName, subIds, alias, ext, desc, tplStr string, jsFns map[string]string) {
	sMu.Lock()
	defer sMu.Unlock()

	//trim, 保证与 GetSQLEntry 的查询键一致
	sqlId = strings.TrimSpace(sqlId)
	dbName = strings.TrimSpace(dbName)

	sEn, ok := sqlMap[sqlId]
	if ok {
		//存在
		sEn.DbName = dbName
		sEn.FileName = fileName
		sEn.SubIds = subIds
		sEn.Alias = alias
		sEn.Ext = ext
		sEn.Desc = desc
		sEn.TplStr = tplStr
		sEn.JsFns = jsFns
		sqlMap[sqlId] = sEn

	} else {
		sqlMap[sqlId] = &sqlEntry{
			SqlId:    sqlId,
			DbName:   dbName,
			FileName: fileName,
			SubIds:   subIds,
			Alias:    alias,
			Ext:      ext,
			Desc:     desc,
			TplStr:   tplStr,
			JsFns:    jsFns,
		}
	}
}

func GetSQLEntry(sqlId string) (*sqlEntry, error) {
	sMu.RLock()
	defer sMu.RUnlock()

	sqlId = strings.TrimSpace(sqlId)
	sEn, ok := sqlMap[sqlId]
	if !ok {
		return nil, fmt.Errorf("sql %s not found", sqlId)
	}
	return sEn, nil
}

// ClearAllSql 清空所有SQL配置
func ClearAllSql() {
	sMu.Lock()
	defer sMu.Unlock()

	for key := range sqlMap {
		delete(sqlMap, key)
	}
}

/**
 * 设置扫描目录
 * @param scanXmlDir 扫描XML目录
 * @param scanIntervalStr 扫描间隔
 */
func SetScanXmlDir(scanXmlDir string, scanIntervalStr string) error {
	scanMu.Lock()
	scanDir = scanXmlDir
	scanMu.Unlock()

	if err := scanSqlXmlDir(scanXmlDir); err != nil {
		return err
	}

	//启动定时器
	return startTimer(scanXmlDir, scanIntervalStr)
}

// 启动定时器(并发安全)
func startTimer(scanXmlDir, scanIntervalStr string) error {
	scanMu.Lock()
	defer scanMu.Unlock()

	return startTimerLocked(scanXmlDir, scanIntervalStr)
}

// startTimerLocked 启动定时器, 调用方必须持有 scanMu
func startTimerLocked(scanXmlDir, scanIntervalStr string) error {
	if strings.TrimSpace(scanXmlDir) == "" {
		return fmt.Errorf("scan dir is empty")
	}

	if scaning {
		return fmt.Errorf("hotUpdate has started")
	}

	//使用局部变量, 避免定时器回调并发读写全局周期
	interval, err := time.ParseDuration(scanIntervalStr)
	if err != nil {
		return err
	}

	scaning = true
	timerId = time.AfterFunc(interval, func() {
		//定时器回调中无法返回错误, 扫描失败时保持上一份配置
		_ = scanSqlXmlDir(scanXmlDir)

		scanMu.Lock()
		defer scanMu.Unlock()

		if timerId != nil {
			timerId.Reset(interval)
		}
	})

	return nil
}

// SetHotUpdate 设置热更新间隔, 传空字符串表示关闭热更新
func SetHotUpdate(scanIntervalStr string) error {
	intervalStr := strings.TrimSpace(scanIntervalStr)

	scanMu.Lock()
	defer scanMu.Unlock()

	if intervalStr == "" {
		stopTimerLocked()
		return nil
	}

	return startTimerLocked(scanDir, intervalStr)
}

// stopTimerLocked 停止定时器, 调用方必须持有 scanMu
func stopTimerLocked() {
	if timerId != nil {
		timerId.Stop()
		timerId = nil
	}

	scaning = false
}

func scanSqlXmlDir(scanXmlDir string) error {
	var (
		modTime time.Time
	)

	xmlFiles, err := sqlXmlFiles(scanXmlDir)
	if err != nil {
		return err
	}

	for _, xmlFile := range xmlFiles {
		xmlInfo, err := os.Stat(xmlFile)
		if err != nil {
			return err
		}

		//获取文件修改时间
		modTime = xmlInfo.ModTime()

		fEn, ok := GetRegFileEntry(xmlFile)
		if ok && !fEn.ModTime.Before(modTime) {
			//不需要更新
			continue
		}

		//更新
		err = readXmlFileInfo(xmlFile, modTime)
		if err != nil {
			return err
		}

	}

	return nil
}

// 获取XmlFile列表
func sqlXmlFiles(dirPath string) ([]string, error) {
	dirs, err := os.ReadDir(dirPath)
	if err != nil {
		return nil, err
	}

	xmlFiles := make([]string, 0)

	for _, dir := range dirs {
		if dir.IsDir() {
			nDirPath := filepath.Join(dirPath, dir.Name())
			sqlXmls, err := sqlXmlFiles(nDirPath)
			if err != nil {
				return nil, err
			}

			xmlFiles = append(xmlFiles, sqlXmls...)
		} else {
			fileName := dir.Name()
			if !strings.HasSuffix(strings.ToLower(fileName), ".xml") {
				//非XML文件,排除
				continue
			}

			if sqlXmlBakReg.MatchString(fileName) {
				//备份文件, 非正式文件排除
				continue
			}

			xmlFiles = append(xmlFiles, filepath.Join(dirPath, dir.Name()))
		}
	}

	return xmlFiles, nil
}

// 判断fileName, 是否已经注册
func GetRegFileEntry(fileName string) (*fileEntry, bool) {
	fMu.RLock()
	defer fMu.RUnlock()

	fEn, ok := fileMap[fileName]
	return fEn, ok
}

// 更新值
func readXmlFileInfo(xmlFile string, modTime time.Time) error {
	var (
		xmlSqls CfgSqls
		fEn     *fileEntry
		sEn     *sqlEntry
		ok      bool
	)

	fMu.Lock()
	defer fMu.Unlock()

	sMu.Lock()
	defer sMu.Unlock()

	xmlData, err := os.ReadFile(xmlFile)
	if err != nil {
		return err
	}

	err = xml.Unmarshal(xmlData, &xmlSqls)
	if err != nil {
		return err
	}

	props := make(map[string]any)
	for _, prop := range xmlSqls.Props.PropArry {
		props[strings.TrimSpace(prop.Name)] = prop.GetPropValue()
	}

	if fEn, ok = fileMap[xmlFile]; ok {
		fEn.JsPath = xmlSqls.JsPath
		fEn.ModTime = modTime
		fEn.Props = props

	} else {
		fEn = &fileEntry{FileName: xmlFile, ModTime: modTime, JsPath: xmlSqls.JsPath, Props: props}
	}

	fileMap[xmlFile] = fEn

	xmlSqlMap := make(map[string]int)

	//更新SQL语句配置
	for _, cfgSql := range xmlSqls.SqlArry {
		sqlId := strings.TrimSpace(cfgSql.Id)
		xmlSqlMap[sqlId] = 0

		sEn, ok = sqlMap[sqlId]
		if ok {
			sEn.DbName = strings.TrimSpace(cfgSql.DbName)
			sEn.FileName = xmlFile
			sEn.SubIds = cfgSql.GetSubIds()
			sEn.Alias = strings.TrimSpace(cfgSql.Alias)
			sEn.Ext = strings.TrimSpace(cfgSql.Ext)
			sEn.Desc = strings.TrimSpace(cfgSql.Desc)
			sEn.TplStr = cfgSql.GetTplStr()
			sEn.JsFns = cfgSql.JsFns.ToMap()
		} else {
			sEn = &sqlEntry{
				SqlId:    sqlId,
				DbName:   strings.TrimSpace(cfgSql.DbName),
				FileName: xmlFile,
				SubIds:   cfgSql.GetSubIds(),
				Alias:    strings.TrimSpace(cfgSql.Alias),
				Ext:      strings.TrimSpace(cfgSql.Ext),
				Desc:     strings.TrimSpace(cfgSql.Desc),
				TplStr:   cfgSql.GetTplStr(),
				JsFns:    cfgSql.JsFns.ToMap(),
			}
		}

		sqlMap[sqlId] = sEn
	}

	delArry := make([]string, 0)
	for sqlId, sqlEn := range sqlMap {
		if sqlEn.FileName != xmlFile {
			//不是同一个文件中的SQL
			continue
		}

		if _, exists := xmlSqlMap[sqlId]; !exists {
			//不在xmlSqlFile文件中, 修改了sqlid的值
			delArry = append(delArry, sqlId)
		}
	}

	//删除
	for _, sqlId := range delArry {
		delete(sqlMap, sqlId)
	}

	return nil
}
