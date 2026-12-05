package bizid

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"strconv"
	"time"

	"github.com/bpcoder16/pixiu/infra/env"
)

// Generate 返回原样前缀 + 应用时区的两位年月日时分秒 + 三位毫秒 + 四位随机数字（0000–9999）。
// 调用前须初始化 Pixiu env；结果可能重复，落库时须通过唯一索引和冲突重试保证唯一。
func Generate(prefix string) (string, error) {
	number, err := rand.Int(rand.Reader, big.NewInt(10000))
	if err != nil {
		return "", fmt.Errorf("generate ID random suffix: %w", err)
	}
	now := time.Now().In(env.TimeLocation())
	// 毫秒和随机尾号合成七位十进制数，前置 1 后取末七位保留前导零。
	var buf [20]byte
	stamp := now.AppendFormat(buf[:0], "060102150405")
	ms := now.Nanosecond() / int(time.Millisecond)
	digits := strconv.AppendInt(stamp, 10_000_000+int64(ms)*10_000+number.Int64(), 10)
	return prefix + string(stamp) + string(digits[len(stamp)+1:]), nil
}
