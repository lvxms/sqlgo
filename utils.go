package sqlgo

// DeepCopyMap 深度复制 map[string]any
func deepCopyMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = deepCopyValue(v)
	}
	return dst
}

func deepCopyValue(v any) any {
	switch val := v.(type) {
	case map[string]any:
		// 嵌套map，递归拷贝
		return deepCopyMap(val)
	case []any:
		// 切片
		newSlice := make([]any, len(val))
		for i, item := range val {
			newSlice[i] = deepCopyValue(item)
		}
		return newSlice
	// 基础类型 string, int, bool, float64 直接返回，值拷贝
	case string, int, int64, bool, float64:
		return val
	default:
		// 其他类型直接返回（如果有结构体需要额外处理）
		return val
	}
}

// 浅合并
func mergeMap(aMap, bMap map[string]any) map[string]any {
	if aMap == nil {
		aMap = make(map[string]any)
	}

	for key, val := range bMap {
		aMap[key] = val
	}

	return aMap
}

func iif(aStr, bStr string) string {
	if aStr != "" {
		return aStr
	}
	return bStr
}

func iifx(defStr string, bStr ...string) string {
	for _, str := range bStr {
		if str != "" {
			return str
		}
	}

	return defStr
}
