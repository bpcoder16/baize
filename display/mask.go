package display

import "unicode/utf8"

// MaskName 对展示名称脱敏，按Unicode码点计数，空值和单字符原样返回，双字符只隐藏尾字。
// 三字符及以上保留首尾，中间分别使用1个、2个、最多3个符号；不裁剪空白或推断姓氏。
// symbols仅取首项，省略、为空或不是合法UTF-8时使用*；非空字符串作为完整符号重复。
// 非法UTF-8名称整体替换为一个符号；组合音标和复合表情不按字素簇分割。
func MaskName(value string, symbols ...string) string {
	symbol := "*"
	if len(symbols) > 0 && symbols[0] != "" && utf8.ValidString(symbols[0]) {
		symbol = symbols[0]
	}
	// 最多只需四个码点确定遮盖长度，剩余部分仍须完整校验。
	var firstEnd, lastStart, count int
	for i := 0; i < len(value); {
		r, size := utf8.DecodeRuneInString(value[i:])
		if r == utf8.RuneError && size == 1 {
			return symbol
		}
		if i == 0 {
			firstEnd = size
		}
		lastStart = i
		count++
		i += size
		if count == 4 && i < len(value) {
			if !utf8.ValidString(value[i:]) {
				return symbol
			}
			_, lastSize := utf8.DecodeLastRuneInString(value)
			return value[:firstEnd] + symbol + symbol + symbol + value[len(value)-lastSize:]
		}
	}
	switch count {
	case 0, 1:
		return value
	case 2:
		return value[:firstEnd] + symbol
	case 3:
		return value[:firstEnd] + symbol + value[lastStart:]
	default:
		return value[:firstEnd] + symbol + symbol + value[lastStart:]
	}
}
